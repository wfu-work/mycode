import SwiftUI
import UIKit

// MARK: - Block AST

public enum MyCodeMarkdownBlock: Equatable, Sendable {
    case heading(level: Int, text: String)
    case paragraph(String)
    case image(ChatImage)
    case codeBlock(language: String, code: String, isClosed: Bool)
    case blockquote([String])
    case unorderedList([ListItem])
    case orderedList([OrderedItem])
    case table(headers: [String], alignments: [TableAlignment], rows: [[String]])
    case thematicBreak

    public struct ListItem: Equatable, Sendable {
        public let indent: Int
        public let checked: Bool? // nil = normal bullet, true/false = task checkbox
        public let text: String

        public init(indent: Int = 0, checked: Bool? = nil, text: String) {
            self.indent = indent
            self.checked = checked
            self.text = text
        }
    }

    public struct OrderedItem: Equatable, Sendable {
        public let indent: Int
        public let number: String
        public let text: String

        public init(indent: Int = 0, number: String, text: String) {
            self.indent = indent
            self.number = number
            self.text = text
        }
    }

    public enum TableAlignment: Equatable, Sendable {
        case leading
        case center
        case trailing
    }
}

// MARK: - Streaming-Safe Single-Pass Block Parser

public enum MyCodeMarkdownParser {
    public static func parse(_ raw: String, images: [ChatImage] = []) -> [MyCodeMarkdownBlock] {
        let normalized = raw
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        let lines = normalized.components(separatedBy: "\n")
        var blocks: [MyCodeMarkdownBlock] = []
        var i = 0

        while i < lines.count {
            let line = lines[i]
            let trimmed = line.trimmingCharacters(in: .whitespaces)

            if trimmed.isEmpty {
                i += 1
                continue
            }

            // 1. Fenced code block (``` or ~~~), gracefully handling unclosed streaming fences.
            if let fence = parseFenceStart(trimmed) {
                var codeLines: [String] = []
                i += 1
                var closed = false
                while i < lines.count {
                    let candidate = lines[i].trimmingCharacters(in: .whitespaces)
                    if isFenceClose(candidate, char: fence.char, minLength: fence.length) {
                        closed = true
                        i += 1
                        break
                    }
                    codeLines.append(lines[i])
                    i += 1
                }
                blocks.append(.codeBlock(
                    language: fence.language,
                    code: codeLines.joined(separator: "\n"),
                    isClosed: closed
                ))
                continue
            }

            // 2. ATX Heading (# to ######)
            if let heading = parseHeading(trimmed) {
                blocks.append(.heading(level: heading.level, text: heading.text))
                i += 1
                continue
            }

            // 3. Thematic break (---, ***, ___)
            if isThematicBreak(trimmed) {
                blocks.append(.thematicBreak)
                i += 1
                continue
            }

            // 4. GitHub-style pipe table (header row + separator row)
            if i + 1 < lines.count,
               let alignments = parseTableSeparator(lines[i + 1]),
               looksLikeTableRow(line) {
                let headers = splitTableCells(line)
                i += 2
                var rows: [[String]] = []
                while i < lines.count {
                    let rowLine = lines[i]
                    let rowTrim = rowLine.trimmingCharacters(in: .whitespaces)
                    if rowTrim.isEmpty || !looksLikeTableRow(rowLine) || isBlockStarter(rowTrim) {
                        break
                    }
                    rows.append(splitTableCells(rowLine))
                    i += 1
                }
                blocks.append(.table(headers: headers, alignments: alignments, rows: rows))
                continue
            }

            // 5. Blockquote (> ...)
            if trimmed.hasPrefix(">") {
                var quoteLines: [String] = []
                while i < lines.count {
                    let qTrim = lines[i].trimmingCharacters(in: .whitespaces)
                    guard qTrim.hasPrefix(">") else { break }
                    var content = String(qTrim.dropFirst())
                    if content.hasPrefix(" ") { content.removeFirst() }
                    quoteLines.append(content)
                    i += 1
                }
                blocks.append(.blockquote(quoteLines))
                continue
            }

            // 6. Unordered / Task list (-, *, +)
            if parseUnorderedItem(line) != nil {
                var items: [MyCodeMarkdownBlock.ListItem] = []
                while i < lines.count {
                    if let item = parseUnorderedItem(lines[i]) {
                        items.append(item)
                        i += 1
                    } else if lines[i].trimmingCharacters(in: .whitespaces).isEmpty {
                        // Allow single blank line between loose list items if next line continues list.
                        if i + 1 < lines.count, parseUnorderedItem(lines[i + 1]) != nil {
                            i += 1
                        } else {
                            break
                        }
                    } else if let last = items.last,
                              lines[i].hasPrefix("  ") || lines[i].hasPrefix("\t"),
                              !isBlockStarter(lines[i].trimmingCharacters(in: .whitespaces)) {
                        let cont = lines[i].trimmingCharacters(in: .whitespaces)
                        items[items.count - 1] = MyCodeMarkdownBlock.ListItem(
                            indent: last.indent,
                            checked: last.checked,
                            text: last.text + "\n" + cont
                        )
                        i += 1
                    } else {
                        break
                    }
                }
                blocks.append(.unorderedList(items))
                continue
            }

            // 7. Ordered list (1. ..., 2) ...)
            if parseOrderedItem(line) != nil {
                var items: [MyCodeMarkdownBlock.OrderedItem] = []
                while i < lines.count {
                    if let item = parseOrderedItem(lines[i]) {
                        items.append(item)
                        i += 1
                    } else if lines[i].trimmingCharacters(in: .whitespaces).isEmpty {
                        if i + 1 < lines.count, parseOrderedItem(lines[i + 1]) != nil {
                            i += 1
                        } else {
                            break
                        }
                    } else if let last = items.last,
                              lines[i].hasPrefix("  ") || lines[i].hasPrefix("\t"),
                              !isBlockStarter(lines[i].trimmingCharacters(in: .whitespaces)) {
                        let cont = lines[i].trimmingCharacters(in: .whitespaces)
                        items[items.count - 1] = MyCodeMarkdownBlock.OrderedItem(
                            indent: last.indent,
                            number: last.number,
                            text: last.text + "\n" + cont
                        )
                        i += 1
                    } else {
                        break
                    }
                }
                blocks.append(.orderedList(items))
                continue
            }

            // 8. Paragraph (collect until blank line or next block starter)
            var paraLines: [String] = [line]
            i += 1
            while i < lines.count {
                let next = lines[i]
                let nextTrim = next.trimmingCharacters(in: .whitespaces)
                if nextTrim.isEmpty || isBlockStarter(nextTrim) || parseUnorderedItem(next) != nil || parseOrderedItem(next) != nil {
                    break
                }
                if i + 1 < lines.count, looksLikeTableRow(next), parseTableSeparator(lines[i + 1]) != nil {
                    break
                }
                paraLines.append(next)
                i += 1
            }
            let paragraph = paraLines.joined(separator: "\n")
            blocks.append(contentsOf: splitImages(paragraph, images: images))
        }

        return blocks
    }

    // Match only host-provided image references, skipping literal examples in code spans.
    private static let imageStart = try! NSRegularExpression(pattern: #"(`+).*?\1|\\.|!\["#, options: .dotMatchesLineSeparators)

    private static func splitImages(_ text: String, images: [ChatImage]) -> [MyCodeMarkdownBlock] {
        guard !images.isEmpty, text.contains("![") else { return [.paragraph(text)] }
        var result: [MyCodeMarkdownBlock] = []
        var cursor = text.startIndex
        func appendText(until end: String.Index) {
            let part = text[cursor..<end].trimmingCharacters(in: .newlines)
            if !part.isEmpty { result.append(.paragraph(part)) }
        }
        for match in imageStart.matches(in: text, range: NSRange(text.startIndex..., in: text)) {
            guard let range = Range(match.range, in: text), range.lowerBound >= cursor,
                  text[range] == "![",
                  let image = images.first(where: { image in
                      guard let token = image.markdown, token.hasPrefix("![") else { return false }
                      return text[range.lowerBound...].hasPrefix(token)
                  }), let token = image.markdown else { continue }
            appendText(until: range.lowerBound)
            result.append(.image(image))
            cursor = text.index(range.lowerBound, offsetBy: token.count)
        }
        appendText(until: text.endIndex)
        return result
    }

    private static func isBlockStarter(_ trimmed: String) -> Bool {
        parseFenceStart(trimmed) != nil
            || parseHeading(trimmed) != nil
            || isThematicBreak(trimmed)
            || trimmed.hasPrefix(">")
    }

    private static func parseFenceStart(_ trimmed: String) -> (char: Character, length: Int, language: String)? {
        guard let first = trimmed.first, first == "`" || first == "~" else { return nil }
        let count = trimmed.prefix(while: { $0 == first }).count
        guard count >= 3 else { return nil }
        let rest = trimmed.dropFirst(count).trimmingCharacters(in: .whitespaces)
        // Inline triple-backtick code span on a single line (e.g. ```code```) is not a fence block.
        if first == "`" && rest.contains("`") { return nil }
        let lang = rest.split(separator: " ").first.map(String.init) ?? ""
        return (first, count, lang)
    }

    private static func isFenceClose(_ trimmed: String, char: Character, minLength: Int) -> Bool {
        guard let first = trimmed.first, first == char else { return false }
        let count = trimmed.prefix(while: { $0 == char }).count
        return count >= minLength && trimmed.dropFirst(count).trimmingCharacters(in: .whitespaces).isEmpty
    }

    private static func parseHeading(_ trimmed: String) -> (level: Int, text: String)? {
        let hashes = trimmed.prefix(while: { $0 == "#" }).count
        guard hashes >= 1, hashes <= 6 else { return nil }
        let after = trimmed.dropFirst(hashes)
        guard after.first == " " || after.first == "\t" else { return nil }
        var title = after.trimmingCharacters(in: .whitespaces)
        // Strip optional closing ATX hashes (`## Title ##`)
        while title.hasSuffix("#") {
            let without = title.dropLast()
            if without.last == " " || without.last == "#" {
                title = String(without).trimmingCharacters(in: .whitespaces)
            } else {
                break
            }
        }
        return (hashes, title)
    }

    private static func isThematicBreak(_ trimmed: String) -> Bool {
        let compact = trimmed.replacingOccurrences(of: " ", with: "")
        guard compact.count >= 3, let first = compact.first, first == "-" || first == "*" || first == "_" else {
            return false
        }
        return compact.allSatisfy { $0 == first }
    }

    private static func leadingIndentLevel(_ line: String) -> Int {
        var spaces = 0
        for ch in line {
            if ch == " " { spaces += 1 }
            else if ch == "\t" { spaces += 2 }
            else { break }
        }
        return min(3, spaces / 2)
    }

    private static func parseUnorderedItem(_ line: String) -> MyCodeMarkdownBlock.ListItem? {
        let indent = leadingIndentLevel(line)
        let trimmed = line.drop(while: { $0 == " " || $0 == "\t" })
        guard let marker = trimmed.first, marker == "-" || marker == "*" || marker == "+" else { return nil }
        let after = trimmed.dropFirst()
        guard after.first == " " || after.first == "\t" else { return nil }
        let content = after.dropFirst().trimmingCharacters(in: .whitespaces)
        guard !content.isEmpty else { return nil }

        // Task list checkbox: `[ ] ` or `[x] ` / `[X] `
        if content.hasPrefix("[ ] ") {
            return MyCodeMarkdownBlock.ListItem(indent: indent, checked: false, text: String(content.dropFirst(4)))
        }
        if content.hasPrefix("[x] ") || content.hasPrefix("[X] ") {
            return MyCodeMarkdownBlock.ListItem(indent: indent, checked: true, text: String(content.dropFirst(4)))
        }
        return MyCodeMarkdownBlock.ListItem(indent: indent, checked: nil, text: content)
    }

    private static func parseOrderedItem(_ line: String) -> MyCodeMarkdownBlock.OrderedItem? {
        let indent = leadingIndentLevel(line)
        let trimmed = line.drop(while: { $0 == " " || $0 == "\t" })
        let digits = trimmed.prefix(while: { $0.isNumber })
        guard !digits.isEmpty, digits.count <= 4 else { return nil }
        let rest = trimmed.dropFirst(digits.count)
        guard let delim = rest.first, delim == "." || delim == ")" else { return nil }
        let after = rest.dropFirst()
        guard after.first == " " || after.first == "\t" else { return nil }
        let content = after.dropFirst().trimmingCharacters(in: .whitespaces)
        guard !content.isEmpty else { return nil }
        return MyCodeMarkdownBlock.OrderedItem(indent: indent, number: String(digits), text: content)
    }

    private static func looksLikeTableRow(_ line: String) -> Bool {
        let t = line.trimmingCharacters(in: .whitespaces)
        return t.contains("|") && t.count >= 3
    }

    private static func splitTableCells(_ line: String) -> [String] {
        var s = line.trimmingCharacters(in: .whitespaces)
        if s.hasPrefix("|") { s.removeFirst() }
        if s.hasSuffix("|") { s.removeLast() }
        return s.split(separator: "|", omittingEmptySubsequences: false)
            .map { $0.trimmingCharacters(in: .whitespaces) }
    }

    private static func parseTableSeparator(_ line: String) -> [MyCodeMarkdownBlock.TableAlignment]? {
        guard looksLikeTableRow(line) else { return nil }
        let cells = splitTableCells(line)
        guard !cells.isEmpty else { return nil }
        var alignments: [MyCodeMarkdownBlock.TableAlignment] = []
        for cell in cells {
            let c = cell.replacingOccurrences(of: " ", with: "")
            guard c.count >= 2 else { return nil }
            let leftColon = c.hasPrefix(":")
            let rightColon = c.hasSuffix(":")
            let dashes = c.trimmingCharacters(in: CharacterSet(charactersIn: ":"))
            guard !dashes.isEmpty, dashes.allSatisfy({ $0 == "-" }) else { return nil }
            if leftColon && rightColon {
                alignments.append(.center)
            } else if rightColon {
                alignments.append(.trailing)
            } else {
                alignments.append(.leading)
            }
        }
        return alignments
    }
}

// MARK: - SwiftUI Renderer

/// Rich, calm native SwiftUI Markdown renderer matching MyCode's desktop design tokens:
/// headings, styled inline code spans, copyable syntax-highlighted code blocks,
/// task/bullet/ordered lists, blockquotes, tables, and thematic breaks.
public struct MyCodeMarkdownView: View {
    public let markdown: String
    private var parsed: [MyCodeMarkdownBlock]?
    private var loadImage: ((ChatImage) async throws -> Data?)?

    init(blocks: [MyCodeMarkdownBlock], compact: Bool, loadImage: @escaping (ChatImage) async throws -> Data?) {
        self.init("", baseFontSize: compact ? 14 : 14.5, compact: compact)
        self.parsed = blocks
        self.loadImage = loadImage
    }

    public var baseFontSize: CGFloat
    public var compact: Bool

    @Environment(\.mycodePalette) private var pal

    public init(_ markdown: String, baseFontSize: CGFloat = 14.5, compact: Bool = false) {
        self.markdown = markdown
        self.baseFontSize = baseFontSize
        self.compact = compact
    }

    public var body: some View {
        let blocks = parsed ?? MyCodeMarkdownParser.parse(markdown)
        VStack(alignment: .leading, spacing: compact ? 7 : 10) {
            ForEach(Array(blocks.enumerated()), id: \.offset) { _, block in
                renderBlock(block)
            }
        }
        .frame(maxWidth: compact ? nil : .infinity, alignment: .leading)
    }

    @ViewBuilder
    private func renderBlock(_ block: MyCodeMarkdownBlock) -> some View {
        switch block {
        case .heading(let level, let text):
            VStack(alignment: .leading, spacing: 5) {
                Text(styledInline(text, fontSize: headingSize(level), weight: headingWeight(level)))
                    .foregroundStyle(pal.text)
                    .tracking(level <= 2 ? -0.25 : -0.1)
                    .lineSpacing(3)
                    .textSelection(.enabled)
                if level <= 2 && !compact {
                    Rectangle()
                        .fill(pal.borderSubtle)
                        .frame(height: 1)
                }
            }
            .padding(.top, level <= 2 ? 4 : 2)

        case .image(let image):
            ChatImagePreview(image: image) { try await loadImage?(image) }

        case .paragraph(let text):
            Text(styledInline(text, fontSize: baseFontSize))
                .foregroundStyle(pal.text)
                .lineSpacing(4)
                .fixedSize(horizontal: false, vertical: true)
                .textSelection(.enabled)

        case .codeBlock(let language, let code, _):
            MyCodeCodeBlockCard(language: language, code: code)

        case .blockquote(let lines):
            VStack(alignment: .leading, spacing: 4) {
                ForEach(Array(lines.enumerated()), id: \.offset) { _, qLine in
                    if !qLine.isEmpty {
                        Text(styledInline(qLine, fontSize: baseFontSize - 0.5))
                            .foregroundStyle(pal.textSecondary)
                            .lineSpacing(3.5)
                            .textSelection(.enabled)
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.leading, 12)
            .padding(.vertical, 6)
            .padding(.trailing, 10)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(pal.surfaceMuted.opacity(0.55))
            )
            .overlay(alignment: .leading) {
                RoundedRectangle(cornerRadius: 2, style: .continuous)
                    .fill(pal.borderStrong)
                    .frame(width: 3)
            }

        case .unorderedList(let items):
            VStack(alignment: .leading, spacing: 5.5) {
                ForEach(Array(items.enumerated()), id: \.offset) { _, item in
                    HStack(alignment: .top, spacing: 8) {
                        if let checked = item.checked {
                            Image(systemName: checked ? "checkmark.square.fill" : "square")
                                .font(.system(size: 13.5, weight: .medium))
                                .foregroundStyle(checked ? pal.success : pal.textMuted)
                                .padding(.top, 2)
                        } else {
                            Circle()
                                .fill(item.indent == 0 ? pal.textSecondary : pal.textMuted)
                                .frame(width: item.indent == 0 ? 5 : 4.5, height: item.indent == 0 ? 5 : 4.5)
                                .padding(.top, 7.5)
                        }
                        Text(styledInline(item.text, fontSize: baseFontSize))
                            .foregroundStyle(item.checked == true ? pal.textMuted : pal.text)
                            .strikethrough(item.checked == true)
                            .lineSpacing(3.5)
                            .fixedSize(horizontal: false, vertical: true)
                            .textSelection(.enabled)
                    }
                    .padding(.leading, CGFloat(item.indent) * 16)
                }
            }

        case .orderedList(let items):
            VStack(alignment: .leading, spacing: 5.5) {
                ForEach(Array(items.enumerated()), id: \.offset) { _, item in
                    HStack(alignment: .top, spacing: 7) {
                        Text("\(item.number).")
                            .font(.system(size: baseFontSize - 1, weight: .semibold, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .frame(minWidth: 20, alignment: .trailing)
                            .padding(.top, 1)
                        Text(styledInline(item.text, fontSize: baseFontSize))
                            .foregroundStyle(pal.text)
                            .lineSpacing(3.5)
                            .fixedSize(horizontal: false, vertical: true)
                            .textSelection(.enabled)
                    }
                    .padding(.leading, CGFloat(item.indent) * 16)
                }
            }

        case .table(let headers, let alignments, let rows):
            markdownTable(headers: headers, alignments: alignments, rows: rows)

        case .thematicBreak:
            Rectangle()
                .fill(pal.borderSubtle)
                .frame(height: 1)
                .padding(.vertical, 4)
        }
    }

    private func markdownTable(
        headers: [String],
        alignments: [MyCodeMarkdownBlock.TableAlignment],
        rows: [[String]]
    ) -> some View {
        let colCount = max(headers.count, alignments.count, rows.map(\.count).max() ?? 0)
        return ScrollView(.horizontal, showsIndicators: false) {
            Grid(alignment: .leading, horizontalSpacing: 0, verticalSpacing: 0) {
                // Header row
                GridRow {
                    ForEach(0..<colCount, id: \.self) { col in
                        let title = col < headers.count ? headers[col] : ""
                        let align = col < alignments.count ? alignments[col] : .leading
                        Text(styledInline(title, fontSize: 12.5, weight: .semibold))
                            .foregroundStyle(pal.text)
                            .multilineTextAlignment(textAlign(align))
                            .frame(minWidth: 72, maxWidth: 220, alignment: frameAlign(align))
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                    }
                }
                .background(pal.codeBg)

                Rectangle()
                    .fill(pal.border)
                    .frame(height: 1)
                    .gridCellUnsizedAxes(.horizontal)

                ForEach(Array(rows.enumerated()), id: \.offset) { rowIdx, row in
                    GridRow {
                        ForEach(0..<colCount, id: \.self) { col in
                            let val = col < row.count ? row[col] : ""
                            let align = col < alignments.count ? alignments[col] : .leading
                            Text(styledInline(val, fontSize: 12.5))
                                .foregroundStyle(pal.textSecondary)
                                .multilineTextAlignment(textAlign(align))
                                .frame(minWidth: 72, maxWidth: 220, alignment: frameAlign(align))
                                .padding(.horizontal, 10)
                                .padding(.vertical, 7.5)
                        }
                    }
                    .background(rowIdx % 2 == 1 ? pal.surfaceMuted.opacity(0.35) : pal.surface)

                    if rowIdx < rows.count - 1 {
                        Rectangle()
                            .fill(pal.borderSubtle)
                            .frame(height: 1)
                            .gridCellUnsizedAxes(.horizontal)
                    }
                }
            }
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(pal.border, lineWidth: 1)
            )
        }
    }

    private func headingSize(_ level: Int) -> CGFloat {
        switch level {
        case 1: baseFontSize + 4
        case 2: baseFontSize + 2.5
        case 3: baseFontSize + 1
        default: baseFontSize
        }
    }

    private func headingWeight(_ level: Int) -> Font.Weight {
        level <= 2 ? .bold : .semibold
    }

    private func frameAlign(_ align: MyCodeMarkdownBlock.TableAlignment) -> Alignment {
        switch align {
        case .leading: .leading
        case .center: .center
        case .trailing: .trailing
        }
    }

    private func textAlign(_ align: MyCodeMarkdownBlock.TableAlignment) -> TextAlignment {
        switch align {
        case .leading: .leading
        case .center: .center
        case .trailing: .trailing
        }
    }

    /// Parses inline Markdown (`**bold**`, `*italic*`, `~~strike~~`, `[link](url)`, `` `code` ``)
    /// and applies MyCode's typography + subtle inline-code pill tint.
    private func styledInline(_ raw: String, fontSize: CGFloat, weight: Font.Weight = .regular) -> AttributedString {
        var attr: AttributedString
        if let parsed = try? AttributedString(
            markdown: raw,
            options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        ) {
            attr = parsed
        } else {
            attr = AttributedString(raw)
        }

        for run in attr.runs {
            let range = run.range
            if let intent = run.inlinePresentationIntent {
                if intent.contains(.code) {
                    attr[range].font = .system(size: max(11.5, fontSize - 1.5), weight: .medium, design: .monospaced)
                    attr[range].backgroundColor = pal.codeBg
                    attr[range].foregroundColor = pal.text
                    continue
                }
                let isBold = intent.contains(.stronglyEmphasized) || weight == .bold || weight == .semibold
                let isItalic = intent.contains(.emphasized)
                var f: Font = .system(size: fontSize, weight: isBold ? .semibold : weight)
                if isItalic { f = f.italic() }
                attr[range].font = f
            } else {
                attr[range].font = .system(size: fontSize, weight: weight)
            }
            if run.link != nil {
                attr[range].foregroundColor = pal.syntaxFunction
                attr[range].underlineStyle = .single
            }
        }
        return attr
    }
}

// MARK: - Copyable Syntax-Highlighted Code Block Card

private struct MyCodeCodeBlockCard: View {
    let language: String
    let code: String

    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n
    @State private var copied = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            // Code card header with language badge + 1-tap copy
            HStack(spacing: 8) {
                Text(language.isEmpty ? "code" : language.lowercased())
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundStyle(pal.textMuted)
                Spacer()
                Button {
                    UIPasteboard.general.string = code
                    MyCodeHaptics.selection()
                    withAnimation(MyCodeMotion.fast) {
                        copied = true
                    }
                    DispatchQueue.main.asyncAfter(deadline: .now() + 1.6) {
                        withAnimation(MyCodeMotion.fast) {
                            copied = false
                        }
                    }
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: copied ? "checkmark" : "doc.on.doc")
                            .font(.system(size: 10.5, weight: .semibold))
                        Text(copied ? l10n.t("code.copied") : l10n.t("code.copy"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .foregroundStyle(copied ? pal.success : pal.textSecondary)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3.5)
                    .background(
                        Capsule()
                            .fill(pal.surface)
                            .overlay(Capsule().strokeBorder(pal.borderSubtle, lineWidth: 1))
                    )
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 7)
            .background(pal.surfaceMuted.opacity(0.75))

            Rectangle().fill(pal.borderSubtle).frame(height: 1)

            ScrollView(.horizontal, showsIndicators: false) {
                Text(MyCodeSyntaxHighlighter.highlight(code, language: language, palette: pal))
                    .font(.system(size: 12, design: .monospaced))
                    .lineSpacing(3.5)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                    .textSelection(.enabled)
            }
        }
        .background(pal.codeBg)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(pal.border, lineWidth: 1)
        )
    }
}

// MARK: - Lightweight Multi-Language Syntax Highlighter

public enum MyCodeSyntaxHighlighter {
    private static let keywordsByLang: [String: [String]] = [
        "go": ["package", "import", "func", "return", "defer", "go", "select", "case", "default", "switch", "if", "else", "for", "range", "var", "const", "type", "struct", "interface", "map", "chan", "make", "new", "nil", "true", "false", "error", "string", "int", "bool", "byte"],
        "swift": ["import", "public", "private", "internal", "fileprivate", "struct", "class", "enum", "protocol", "extension", "func", "var", "let", "return", "if", "else", "guard", "switch", "case", "default", "for", "in", "while", "async", "await", "throws", "try", "catch", "nil", "true", "false", "self", "Self", "some", "any", "init"],
        "ts": ["import", "export", "from", "const", "let", "var", "function", "return", "async", "await", "if", "else", "for", "of", "in", "switch", "case", "type", "interface", "class", "extends", "new", "null", "undefined", "true", "false", "try", "catch", "throw"],
        "js": ["import", "export", "from", "const", "let", "var", "function", "return", "async", "await", "if", "else", "for", "of", "in", "switch", "case", "class", "extends", "new", "null", "undefined", "true", "false", "try", "catch", "throw"],
        "py": ["import", "from", "as", "def", "class", "return", "if", "elif", "else", "for", "in", "while", "with", "try", "except", "finally", "raise", "async", "await", "None", "True", "False", "lambda", "pass", "yield"],
        "sh": ["if", "then", "else", "fi", "for", "do", "done", "while", "case", "esac", "export", "local", "return", "echo", "cd", "git", "go", "curl", "npm", "pnpm"],
        "json": ["true", "false", "null"]
    ]

    public static func highlight(_ code: String, language: String, palette pal: MyCodePalette) -> AttributedString {
        let lines = code.components(separatedBy: "\n")
        var result = AttributedString()
        let normLang = normalizeLang(language)

        for (idx, line) in lines.enumerated() {
            result.append(highlightLine(line, normLang: normLang, palette: pal))
            if idx < lines.count - 1 {
                result.append(AttributedString("\n"))
            }
        }
        return result
    }

    public static func highlightLine(_ line: String, language: String, palette pal: MyCodePalette) -> AttributedString {
        highlightLine(line, normLang: normalizeLang(language), palette: pal)
    }

    private static func normalizeLang(_ raw: String) -> String {
        switch raw.lowercased() {
        case "go", "golang": return "go"
        case "swift": return "swift"
        case "ts", "tsx", "typescript": return "ts"
        case "js", "jsx", "javascript": return "js"
        case "py", "python": return "py"
        case "sh", "bash", "zsh", "shell": return "sh"
        case "json", "jsonc": return "json"
        default: return "go"
        }
    }

    private static func highlightLine(_ code: String, normLang: String, palette pal: MyCodePalette) -> AttributedString {
        var attr = AttributedString(code)
        attr.foregroundColor = pal.text

        let commentToken: String? = switch normLang {
        case "py", "sh": "#"
        case "json": nil
        default: "//"
        }

        var activeCode = code
        if let token = commentToken, let commentRange = findCommentStart(in: code, token: token) {
            let prefix = String(code[..<commentRange.lowerBound])
            let commentStart = attr.index(attr.startIndex, offsetByCharacters: prefix.count)
            attr[commentStart..<attr.endIndex].foregroundColor = pal.syntaxComment
            activeCode = prefix
        }

        if let kws = keywordsByLang[normLang] {
            for kw in kws {
                applyRegex("\\b\(kw)\\b", to: &attr, source: activeCode, color: pal.syntaxKeyword)
            }
        }
        applyRegex("\"([^\"\\\\]|\\\\.)*\"", to: &attr, source: activeCode, color: pal.syntaxString)
        applyRegex("'([^'\\\\]|\\\\.)*'", to: &attr, source: activeCode, color: pal.syntaxString)
        applyRegex("\\b[0-9]+(\\.[0-9]+)?\\b", to: &attr, source: activeCode, color: pal.syntaxNumber)
        return attr
    }

    /// Avoids treating `//` inside `"http://..."` as a line comment.
    private static func findCommentStart(in line: String, token: String) -> Range<String.Index>? {
        var inDouble = false
        var inSingle = false
        var escaped = false
        var idx = line.startIndex
        while idx < line.endIndex {
            let ch = line[idx]
            if escaped {
                escaped = false
            } else if ch == "\\" {
                escaped = true
            } else if ch == "\"" && !inSingle {
                inDouble.toggle()
            } else if ch == "'" && !inDouble {
                inSingle.toggle()
            } else if !inDouble && !inSingle && line[idx...].hasPrefix(token) {
                let end = line.index(idx, offsetBy: token.count)
                return idx..<end
            }
            idx = line.index(after: idx)
        }
        return nil
    }

    private static func applyRegex(_ pattern: String, to attr: inout AttributedString, source: String, color: Color) {
        guard !source.isEmpty, let regex = try? NSRegularExpression(pattern: pattern) else { return }
        let nsRange = NSRange(source.startIndex..., in: source)
        for match in regex.matches(in: source, range: nsRange) {
            guard let swiftRange = Range(match.range, in: source) else { continue }
            let lowerOffset = source.distance(from: source.startIndex, to: swiftRange.lowerBound)
            let upperOffset = source.distance(from: source.startIndex, to: swiftRange.upperBound)
            let start = attr.index(attr.startIndex, offsetByCharacters: lowerOffset)
            let end = attr.index(attr.startIndex, offsetByCharacters: upperOffset)
            attr[start..<end].foregroundColor = color
        }
    }
}
