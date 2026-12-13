package com.xiaoxi.mycode.ui.components

import android.content.ClipData
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.CheckBox
import androidx.compose.material.icons.rounded.CheckBoxOutlineBlank
import androidx.compose.material.icons.rounded.ContentCopy
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.toClipEntry
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.xiaoxi.mycode.model.ChatImage
import com.xiaoxi.mycode.ui.theme.MyCodePalette
import com.xiaoxi.mycode.ui.theme.LocalMyCodeL10n
import com.xiaoxi.mycode.ui.theme.LocalMyCodePalette
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

// MARK: - Block AST

sealed class MyCodeMarkdownBlock {
    data class Heading(val level: Int, val text: String) : MyCodeMarkdownBlock()
    data class Image(val image: ChatImage) : MyCodeMarkdownBlock()
    data class Paragraph(val text: String) : MyCodeMarkdownBlock()
    data class CodeBlock(val language: String, val code: String, val isClosed: Boolean) : MyCodeMarkdownBlock()
    data class Blockquote(val lines: List<String>) : MyCodeMarkdownBlock()
    data class UnorderedList(val items: List<ListItem>) : MyCodeMarkdownBlock()
    data class OrderedList(val items: List<OrderedItem>) : MyCodeMarkdownBlock()
    data class Table(
        val headers: List<String>,
        val alignments: List<TableAlignment>,
        val rows: List<List<String>>
    ) : MyCodeMarkdownBlock()

    data object ThematicBreak : MyCodeMarkdownBlock()

    data class ListItem(val indent: Int = 0, val checked: Boolean? = null, val text: String)
    data class OrderedItem(val indent: Int = 0, val number: String, val text: String)
    enum class TableAlignment { LEADING, CENTER, TRAILING }
}

// MARK: - Streaming-Safe Single-Pass Markdown Parser (Pure Kotlin, JVM-testable)

object MyCodeMarkdownParser {
    fun parse(raw: String, images: List<ChatImage> = emptyList()): List<MyCodeMarkdownBlock> {
        val lines = raw.replace("\r\n", "\n").replace("\r", "\n").split("\n")
        val blocks = mutableListOf<MyCodeMarkdownBlock>()
        var i = 0

        while (i < lines.size) {
            val line = lines[i]
            val trimmed = line.trim()
            if (trimmed.isEmpty()) {
                i++
                continue
            }

            // 1. Fenced code block (``` or ~~~)
            val fence = parseFenceStart(trimmed)
            if (fence != null) {
                val codeLines = mutableListOf<String>()
                i++
                var closed = false
                while (i < lines.size) {
                    val cand = lines[i].trim()
                    if (isFenceClose(cand, fence.first, fence.second)) {
                        closed = true
                        i++
                        break
                    }
                    codeLines.add(lines[i])
                    i++
                }
                blocks.add(MyCodeMarkdownBlock.CodeBlock(fence.third, codeLines.joinToString("\n"), closed))
                continue
            }

            // 2. ATX Heading
            val heading = parseHeading(trimmed)
            if (heading != null) {
                blocks.add(MyCodeMarkdownBlock.Heading(heading.first, heading.second))
                i++
                continue
            }

            // 3. Thematic break
            if (isThematicBreak(trimmed)) {
                blocks.add(MyCodeMarkdownBlock.ThematicBreak)
                i++
                continue
            }

            // 4. Pipe table
            if (i + 1 < lines.size && looksLikeTableRow(line)) {
                val aligns = parseTableSeparator(lines[i + 1])
                if (aligns != null) {
                    val headers = splitTableCells(line)
                    i += 2
                    val rows = mutableListOf<List<String>>()
                    while (i < lines.size) {
                        val rLine = lines[i]
                        val rTrim = rLine.trim()
                        if (rTrim.isEmpty() || !looksLikeTableRow(rLine) || isBlockStarter(rTrim)) break
                        rows.add(splitTableCells(rLine))
                        i++
                    }
                    blocks.add(MyCodeMarkdownBlock.Table(headers, aligns, rows))
                    continue
                }
            }

            // 5. Blockquote
            if (trimmed.startsWith(">")) {
                val qLines = mutableListOf<String>()
                while (i < lines.size) {
                    val qt = lines[i].trim()
                    if (!qt.startsWith(">")) break
                    var body = qt.drop(1)
                    if (body.startsWith(" ")) body = body.drop(1)
                    qLines.add(body)
                    i++
                }
                blocks.add(MyCodeMarkdownBlock.Blockquote(qLines))
                continue
            }

            // 6. Unordered / Task list
            if (parseUnorderedItem(line) != null) {
                val items = mutableListOf<MyCodeMarkdownBlock.ListItem>()
                while (i < lines.size) {
                    val item = parseUnorderedItem(lines[i])
                    if (item != null) {
                        items.add(item)
                        i++
                    } else if (lines[i].trim().isEmpty()) {
                        if (i + 1 < lines.size && parseUnorderedItem(lines[i + 1]) != null) i++ else break
                    } else if (items.isNotEmpty() && (lines[i].startsWith("  ") || lines[i].startsWith("\t")) && !isBlockStarter(lines[i].trim())) {
                        val last = items.last()
                        items[items.lastIndex] = last.copy(text = last.text + "\n" + lines[i].trim())
                        i++
                    } else break
                }
                blocks.add(MyCodeMarkdownBlock.UnorderedList(items))
                continue
            }

            // 7. Ordered list
            if (parseOrderedItem(line) != null) {
                val items = mutableListOf<MyCodeMarkdownBlock.OrderedItem>()
                while (i < lines.size) {
                    val item = parseOrderedItem(lines[i])
                    if (item != null) {
                        items.add(item)
                        i++
                    } else if (lines[i].trim().isEmpty()) {
                        if (i + 1 < lines.size && parseOrderedItem(lines[i + 1]) != null) i++ else break
                    } else if (items.isNotEmpty() && (lines[i].startsWith("  ") || lines[i].startsWith("\t")) && !isBlockStarter(lines[i].trim())) {
                        val last = items.last()
                        items[items.lastIndex] = last.copy(text = last.text + "\n" + lines[i].trim())
                        i++
                    } else break
                }
                blocks.add(MyCodeMarkdownBlock.OrderedList(items))
                continue
            }

            // 8. Paragraph
            val para = mutableListOf(line)
            i++
            while (i < lines.size) {
                val next = lines[i]
                val nt = next.trim()
                if (nt.isEmpty() || isBlockStarter(nt) || parseUnorderedItem(next) != null || parseOrderedItem(next) != null) break
                if (i + 1 < lines.size && looksLikeTableRow(next) && parseTableSeparator(lines[i + 1]) != null) break
                para.add(next)
                i++
            }
            blocks.addAll(splitImages(para.joinToString("\n"), images))
        }
        return blocks
    }

    // Match only host-provided image references, skipping literal examples in code spans.
    private val imageStart = Regex("""(`+).*?\1|\\.|!\[""", RegexOption.DOT_MATCHES_ALL)

    private fun splitImages(text: String, images: List<ChatImage>): List<MyCodeMarkdownBlock> {
        if (images.isEmpty() || "![" !in text) return listOf(MyCodeMarkdownBlock.Paragraph(text))
        val result = mutableListOf<MyCodeMarkdownBlock>()
        var cursor = 0
        fun appendText(end: Int) {
            val part = text.substring(cursor, end).trim('\n')
            if (part.isNotEmpty()) result.add(MyCodeMarkdownBlock.Paragraph(part))
        }
        for (match in imageStart.findAll(text)) {
            val start = match.range.first
            if (start < cursor || match.value != "![") continue
            val image = images.firstOrNull {
                val token = it.markdown
                token != null && token.startsWith("![") && text.startsWith(token, start)
            } ?: continue
            appendText(start)
            result.add(MyCodeMarkdownBlock.Image(image))
            cursor = start + image.markdown.orEmpty().length
        }
        appendText(text.length)
        return result
    }

    private fun isBlockStarter(trimmed: String): Boolean =
        parseFenceStart(trimmed) != null || parseHeading(trimmed) != null || isThematicBreak(trimmed) || trimmed.startsWith(">")

    private fun parseFenceStart(trimmed: String): Triple<Char, Int, String>? {
        val ch = trimmed.firstOrNull() ?: return null
        if (ch != '`' && ch != '~') return null
        val count = trimmed.takeWhile { it == ch }.length
        if (count < 3) return null
        val rest = trimmed.drop(count).trim()
        if (ch == '`' && rest.contains('`')) return null
        val lang = rest.split(" ").firstOrNull().orEmpty()
        return Triple(ch, count, lang)
    }

    private fun isFenceClose(trimmed: String, ch: Char, minLen: Int): Boolean {
        if (trimmed.firstOrNull() != ch) return false
        val count = trimmed.takeWhile { it == ch }.length
        return count >= minLen && trimmed.drop(count).trim().isEmpty()
    }

    private fun parseHeading(trimmed: String): Pair<Int, String>? {
        val hashes = trimmed.takeWhile { it == '#' }.length
        if (hashes !in 1..6) return null
        val after = trimmed.drop(hashes)
        if (!after.startsWith(" ") && !after.startsWith("\t")) return null
        var title = after.trim()
        while (title.endsWith("#")) {
            val without = title.dropLast(1)
            if (without.endsWith(" ") || without.endsWith("#")) title = without.trim() else break
        }
        return hashes to title
    }

    private fun isThematicBreak(trimmed: String): Boolean {
        val compact = trimmed.replace(" ", "")
        if (compact.length < 3) return false
        val ch = compact.first()
        return (ch == '-' || ch == '*' || ch == '_') && compact.all { it == ch }
    }

    private fun indentLevel(line: String): Int {
        var spaces = 0
        for (c in line) {
            when (c) {
                ' ' -> spaces++
                '\t' -> spaces += 2
                else -> break
            }
        }
        return (spaces / 2).coerceAtMost(3)
    }

    private fun parseUnorderedItem(line: String): MyCodeMarkdownBlock.ListItem? {
        val indent = indentLevel(line)
        val trimmed = line.dropWhile { it == ' ' || it == '\t' }
        val marker = trimmed.firstOrNull() ?: return null
        if (marker != '-' && marker != '*' && marker != '+') return null
        val after = trimmed.drop(1)
        if (!after.startsWith(" ") && !after.startsWith("\t")) return null
        val content = after.drop(1).trim()
        if (content.isEmpty()) return null
        return when {
            content.startsWith("[ ] ") -> MyCodeMarkdownBlock.ListItem(indent, false, content.drop(4))
            content.startsWith("[x] ") || content.startsWith("[X] ") -> MyCodeMarkdownBlock.ListItem(indent, true, content.drop(4))
            else -> MyCodeMarkdownBlock.ListItem(indent, null, content)
        }
    }

    private fun parseOrderedItem(line: String): MyCodeMarkdownBlock.OrderedItem? {
        val indent = indentLevel(line)
        val trimmed = line.dropWhile { it == ' ' || it == '\t' }
        val digits = trimmed.takeWhile { it.isDigit() }
        if (digits.isEmpty() || digits.length > 4) return null
        val rest = trimmed.drop(digits.length)
        val delim = rest.firstOrNull() ?: return null
        if (delim != '.' && delim != ')') return null
        val after = rest.drop(1)
        if (!after.startsWith(" ") && !after.startsWith("\t")) return null
        val content = after.drop(1).trim()
        if (content.isEmpty()) return null
        return MyCodeMarkdownBlock.OrderedItem(indent, digits, content)
    }

    private fun looksLikeTableRow(line: String): Boolean {
        val t = line.trim()
        return t.contains('|') && t.length >= 3
    }

    private fun splitTableCells(line: String): List<String> {
        var s = line.trim()
        if (s.startsWith("|")) s = s.drop(1)
        if (s.endsWith("|")) s = s.dropLast(1)
        return s.split("|").map { it.trim() }
    }

    private fun parseTableSeparator(line: String): List<MyCodeMarkdownBlock.TableAlignment>? {
        if (!looksLikeTableRow(line)) return null
        val cells = splitTableCells(line)
        if (cells.isEmpty()) return null
        val aligns = mutableListOf<MyCodeMarkdownBlock.TableAlignment>()
        for (cell in cells) {
            val c = cell.replace(" ", "")
            if (c.length < 2) return null
            val left = c.startsWith(":")
            val right = c.endsWith(":")
            val dashes = c.trim(':')
            if (dashes.isEmpty() || !dashes.all { it == '-' }) return null
            aligns.add(
                when {
                    left && right -> MyCodeMarkdownBlock.TableAlignment.CENTER
                    right -> MyCodeMarkdownBlock.TableAlignment.TRAILING
                    else -> MyCodeMarkdownBlock.TableAlignment.LEADING
                }
            )
        }
        return aligns
    }
}

// MARK: - Multi-Language Syntax Highlighter

object MyCodeSyntaxHighlighter {
    private val keywordsByLang = mapOf(
        "go" to setOf("package", "import", "func", "return", "defer", "go", "select", "case", "default", "switch", "if", "else", "for", "range", "var", "const", "type", "struct", "interface", "map", "chan", "make", "new", "nil", "true", "false", "error", "string", "int", "bool", "byte"),
        "kotlin" to setOf("package", "import", "class", "data", "sealed", "enum", "object", "interface", "fun", "val", "var", "return", "if", "else", "when", "for", "in", "while", "suspend", "private", "public", "internal", "override", "companion", "null", "true", "false", "this", "try", "catch"),
        "swift" to setOf("import", "public", "private", "struct", "class", "enum", "protocol", "extension", "func", "var", "let", "return", "if", "else", "guard", "switch", "case", "for", "in", "while", "async", "await", "throws", "try", "catch", "nil", "true", "false", "self", "init"),
        "ts" to setOf("import", "export", "from", "const", "let", "var", "function", "return", "async", "await", "if", "else", "for", "of", "in", "switch", "case", "type", "interface", "class", "extends", "new", "null", "undefined", "true", "false", "try", "catch", "throw"),
        "py" to setOf("import", "from", "as", "def", "class", "return", "if", "elif", "else", "for", "in", "while", "with", "try", "except", "finally", "raise", "async", "await", "None", "True", "False", "lambda", "pass", "yield"),
        "sh" to setOf("if", "then", "else", "fi", "for", "do", "done", "while", "case", "esac", "export", "local", "return", "echo", "cd", "git", "go", "curl", "npm", "gradle"),
        "json" to setOf("true", "false", "null")
    )

    private val stringRegex = Regex("\"([^\"\\\\]|\\\\.)*\"|'([^'\\\\]|\\\\.)*'")
    private val numberRegex = Regex("\\b[0-9]+(\\.[0-9]+)?\\b")
    private val wordRegex = Regex("\\b[A-Za-z_][A-Za-z0-9_]*\\b")

    private fun normalize(lang: String): String = when (lang.lowercase()) {
        "go", "golang" -> "go"
        "kt", "kts", "kotlin" -> "kotlin"
        "swift" -> "swift"
        "ts", "tsx", "typescript", "js", "jsx", "javascript" -> "ts"
        "py", "python" -> "py"
        "sh", "bash", "zsh", "shell" -> "sh"
        "json", "jsonc" -> "json"
        else -> "go"
    }

    fun highlight(code: String, language: String, pal: MyCodePalette): AnnotatedString {
        val norm = normalize(language)
        val lines = code.split("\n")
        return buildAnnotatedString {
            lines.forEachIndexed { idx, line ->
                append(highlightLine(line, norm, pal))
                if (idx < lines.lastIndex) append("\n")
            }
        }
    }

    fun highlightLine(line: String, language: String, pal: MyCodePalette): AnnotatedString {
        val norm = normalize(language)
        val commentToken = when (norm) {
            "py", "sh" -> "#"
            "json" -> null
            else -> "//"
        }
        val commentIdx = if (commentToken != null) findCommentIndex(line, commentToken) else -1
        val activePart = if (commentIdx >= 0) line.substring(0, commentIdx) else line
        val kws = keywordsByLang[norm].orEmpty()

        return buildAnnotatedString {
            append(line)
            addStyle(SpanStyle(color = pal.text), 0, line.length)
            if (commentIdx >= 0) {
                addStyle(SpanStyle(color = pal.syntaxComment), commentIdx, line.length)
            }
            for (m in wordRegex.findAll(activePart)) {
                if (m.value in kws) {
                    addStyle(SpanStyle(color = pal.syntaxKeyword, fontWeight = FontWeight.Medium), m.range.first, m.range.last + 1)
                }
            }
            for (m in numberRegex.findAll(activePart)) {
                addStyle(SpanStyle(color = pal.syntaxNumber), m.range.first, m.range.last + 1)
            }
            for (m in stringRegex.findAll(activePart)) {
                addStyle(SpanStyle(color = pal.syntaxString), m.range.first, m.range.last + 1)
            }
        }
    }

    private fun findCommentIndex(line: String, token: String): Int {
        var inDouble = false
        var inSingle = false
        var escaped = false
        for (i in line.indices) {
            val c = line[i]
            if (escaped) {
                escaped = false
            } else if (c == '\\') {
                escaped = true
            } else if (c == '"' && !inSingle) {
                inDouble = !inDouble
            } else if (c == '\'' && !inDouble) {
                inSingle = !inSingle
            } else if (!inDouble && !inSingle && line.startsWith(token, i)) {
                return i
            }
        }
        return -1
    }
}

// MARK: - Inline Markdown Builder

private val inlineTokenRegex = Regex(
    """(`[^`\n]+`)|(\*\*[^*\n]+\*\*)|(~~[^~\n]+~~)|(\[([^\]\n]+)\]\(([^)\n]+)\))|(\*[^*\n]+\*)"""
)

fun buildInlineMarkdown(
    text: String,
    pal: MyCodePalette,
    baseSize: TextUnit,
    baseWeight: FontWeight = FontWeight.Normal,
    baseColor: Color = pal.text
): AnnotatedString = buildAnnotatedString {
    var cursor = 0
    for (m in inlineTokenRegex.findAll(text)) {
        if (m.range.first > cursor) {
            append(text.substring(cursor, m.range.first))
        }
        val full = m.value
        when {
            full.startsWith("`") -> {
                val inner = full.drop(1).dropLast(1)
                val start = length
                append(" $inner ")
                addStyle(
                    SpanStyle(
                        fontFamily = FontFamily.Monospace,
                        fontSize = (baseSize.value - 1.5f).coerceAtLeast(11f).sp,
                        fontWeight = FontWeight.Medium,
                        background = pal.codeBg,
                        color = pal.text
                    ),
                    start,
                    length
                )
            }
            full.startsWith("**") -> {
                val inner = full.drop(2).dropLast(2)
                val start = length
                append(inner)
                addStyle(SpanStyle(fontWeight = FontWeight.SemiBold, color = baseColor), start, length)
            }
            full.startsWith("~~") -> {
                val inner = full.drop(2).dropLast(2)
                val start = length
                append(inner)
                addStyle(SpanStyle(textDecoration = TextDecoration.LineThrough, color = pal.textMuted), start, length)
            }
            full.startsWith("[") -> {
                val label = m.groups[5]?.value ?: full
                val start = length
                append(label)
                addStyle(
                    SpanStyle(
                        color = pal.syntaxFunction,
                        textDecoration = TextDecoration.Underline,
                        fontWeight = FontWeight.Medium
                    ),
                    start,
                    length
                )
            }
            full.startsWith("*") -> {
                val inner = full.drop(1).dropLast(1)
                val start = length
                append(inner)
                addStyle(SpanStyle(fontStyle = FontStyle.Italic), start, length)
            }
            else -> append(full)
        }
        cursor = m.range.last + 1
    }
    if (cursor < text.length) {
        append(text.substring(cursor))
    }
    addStyle(SpanStyle(fontSize = baseSize, fontWeight = baseWeight, color = baseColor), 0, length)
}

// MARK: - Compose Markdown Renderer

@Composable
fun MyCodeMarkdownView(
    markdown: String,
    modifier: Modifier = Modifier,
    baseFontSize: TextUnit = 14.5.sp,
    compact: Boolean = false
) {
    val blocks = remember(markdown) { MyCodeMarkdownParser.parse(markdown) }
    MyCodeMarkdownView(blocks, modifier, baseFontSize, compact) {}
}

@Composable
internal fun MyCodeMarkdownView(
    blocks: List<MyCodeMarkdownBlock>,
    modifier: Modifier = Modifier,
    baseFontSize: TextUnit = 14.5.sp,
    compact: Boolean = false,
    preview: @Composable (ChatImage) -> Unit
) {
    val pal = LocalMyCodePalette.current

    SelectionContainer {
        Column(
            modifier = modifier,
            verticalArrangement = Arrangement.spacedBy(if (compact) 6.dp else 10.dp)
        ) {
            blocks.forEach { block ->
                when (block) {
                    is MyCodeMarkdownBlock.Heading -> {
                        val size = when (block.level) {
                            1 -> (baseFontSize.value + 4f).sp
                            2 -> (baseFontSize.value + 2.5f).sp
                            3 -> (baseFontSize.value + 1f).sp
                            else -> baseFontSize
                        }
                        val weight = if (block.level <= 2) FontWeight.Bold else FontWeight.SemiBold
                        Column(
                            modifier = Modifier.padding(top = if (block.level <= 2) 4.dp else 2.dp),
                            verticalArrangement = Arrangement.spacedBy(5.dp)
                        ) {
                            Text(
                                text = buildInlineMarkdown(block.text, pal, size, weight),
                                lineHeight = (size.value + 6f).sp
                            )
                            if (block.level <= 2 && !compact) {
                                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                            }
                        }
                    }

                    is MyCodeMarkdownBlock.Image -> preview(block.image)

                    is MyCodeMarkdownBlock.Paragraph -> {
                        Text(
                            text = buildInlineMarkdown(block.text, pal, baseFontSize),
                            lineHeight = (baseFontSize.value + 6.5f).sp
                        )
                    }

                    is MyCodeMarkdownBlock.CodeBlock -> {
                        MyCodeCodeBlockCard(language = block.language, code = block.code)
                    }

                    is MyCodeMarkdownBlock.Blockquote -> {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .background(pal.surfaceMuted.copy(alpha = 0.55f))
                        ) {
                            Box(
                                modifier = Modifier
                                    .width(3.dp)
                                    .fillMaxHeight()
                                    .background(pal.borderStrong)
                            )
                            Column(
                                modifier = Modifier.padding(horizontal = 11.dp, vertical = 7.dp),
                                verticalArrangement = Arrangement.spacedBy(4.dp)
                            ) {
                                block.lines.filter { it.isNotEmpty() }.forEach { qLine ->
                                    Text(
                                        text = buildInlineMarkdown(qLine, pal, (baseFontSize.value - 0.5f).sp, baseColor = pal.textSecondary),
                                        lineHeight = (baseFontSize.value + 5f).sp
                                    )
                                }
                            }
                        }
                    }

                    is MyCodeMarkdownBlock.UnorderedList -> {
                        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                            block.items.forEach { item ->
                                Row(
                                    modifier = Modifier.padding(start = (item.indent * 16).dp),
                                    verticalAlignment = Alignment.Top,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                                ) {
                                    if (item.checked != null) {
                                        Icon(
                                            imageVector = if (item.checked) Icons.Rounded.CheckBox else Icons.Rounded.CheckBoxOutlineBlank,
                                            contentDescription = null,
                                            tint = if (item.checked) pal.success else pal.textMuted,
                                            modifier = Modifier.padding(top = 2.dp).size(15.dp)
                                        )
                                    } else {
                                        Box(
                                            modifier = Modifier
                                                .padding(top = 8.dp)
                                                .size(if (item.indent == 0) 5.dp else 4.dp)
                                                .clip(CircleShape)
                                                .background(if (item.indent == 0) pal.textSecondary else pal.textMuted)
                                        )
                                    }
                                    Text(
                                        text = buildInlineMarkdown(
                                            item.text,
                                            pal,
                                            baseFontSize,
                                            baseColor = if (item.checked == true) pal.textMuted else pal.text
                                        ),
                                        textDecoration = if (item.checked == true) TextDecoration.LineThrough else null,
                                        lineHeight = (baseFontSize.value + 5.5f).sp,
                                        modifier = Modifier.weight(1f)
                                    )
                                }
                            }
                        }
                    }

                    is MyCodeMarkdownBlock.OrderedList -> {
                        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                            block.items.forEach { item ->
                                Row(
                                    modifier = Modifier.padding(start = (item.indent * 16).dp),
                                    verticalAlignment = Alignment.Top,
                                    horizontalArrangement = Arrangement.spacedBy(7.dp)
                                ) {
                                    Text(
                                        text = "${item.number}.",
                                        fontSize = (baseFontSize.value - 1f).sp,
                                        fontWeight = FontWeight.SemiBold,
                                        fontFamily = FontFamily.Monospace,
                                        color = pal.textMuted,
                                        modifier = Modifier.widthIn(min = 20.dp),
                                        textAlign = TextAlign.End
                                    )
                                    Text(
                                        text = buildInlineMarkdown(item.text, pal, baseFontSize),
                                        lineHeight = (baseFontSize.value + 5.5f).sp,
                                        modifier = Modifier.weight(1f)
                                    )
                                }
                            }
                        }
                    }

                    is MyCodeMarkdownBlock.Table -> {
                        MarkdownTableCard(block, pal)
                    }

                    MyCodeMarkdownBlock.ThematicBreak -> {
                        HorizontalDivider(
                            modifier = Modifier.padding(vertical = 4.dp),
                            thickness = 1.dp,
                            color = pal.borderSubtle
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun MyCodeCodeBlockCard(language: String, code: String) {
    val pal = LocalMyCodePalette.current
    val l10n = LocalMyCodeL10n.current
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    var copied by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.codeBg)
            .border(1.dp, pal.border, RoundedCornerShape(12.dp))
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.surfaceMuted.copy(alpha = 0.75f))
                .padding(horizontal = 12.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                text = language.ifEmpty { "code" }.lowercase(),
                fontSize = 11.sp,
                fontWeight = FontWeight.Medium,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted
            )
            Spacer(Modifier.weight(1f))
            Row(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(pal.surface)
                    .border(1.dp, pal.borderSubtle, CircleShape)
                    .clickable {
                        scope.launch {
                            clipboard.setClipEntry(
                                ClipData.newPlainText(language.ifEmpty { "code" }, code).toClipEntry()
                            )
                            copied = true
                            delay(1600)
                            copied = false
                        }
                    }
                    .padding(horizontal = 8.dp, vertical = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                Icon(
                    imageVector = if (copied) Icons.Rounded.Check else Icons.Rounded.ContentCopy,
                    contentDescription = null,
                    tint = if (copied) pal.success else pal.textSecondary,
                    modifier = Modifier.size(11.dp)
                )
                Text(
                    text = if (copied) l10n.t("code.copied") else l10n.t("code.copy"),
                    fontSize = 11.sp,
                    fontWeight = FontWeight.Medium,
                    color = if (copied) pal.success else pal.textSecondary
                )
            }
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 12.dp, vertical = 10.dp)
        ) {
            Text(
                text = MyCodeSyntaxHighlighter.highlight(code, language, pal),
                fontSize = 12.sp,
                fontFamily = FontFamily.Monospace,
                lineHeight = 17.sp
            )
        }
    }
}

@Composable
private fun MarkdownTableCard(table: MyCodeMarkdownBlock.Table, pal: MyCodePalette) {
    val colCount = maxOf(table.headers.size, table.alignments.size, table.rows.maxOfOrNull { it.size } ?: 0)
    if (colCount == 0) return

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
    ) {
        Column(
            modifier = Modifier
                .clip(RoundedCornerShape(12.dp))
                .border(1.dp, pal.border, RoundedCornerShape(12.dp))
        ) {
            Row(modifier = Modifier.background(pal.codeBg)) {
                for (c in 0 until colCount) {
                    val h = table.headers.getOrElse(c) { "" }
                    val align = table.alignments.getOrElse(c) { MyCodeMarkdownBlock.TableAlignment.LEADING }
                    Text(
                        text = buildInlineMarkdown(h, pal, 12.5.sp, FontWeight.SemiBold),
                        textAlign = align.toTextAlign(),
                        modifier = Modifier
                            .width(124.dp)
                            .padding(horizontal = 10.dp, vertical = 8.dp)
                    )
                }
            }
            HorizontalDivider(thickness = 1.dp, color = pal.border)
            table.rows.forEachIndexed { rIdx, row ->
                Row(
                    modifier = Modifier.background(
                        if (rIdx % 2 == 1) pal.surfaceMuted.copy(alpha = 0.35f) else pal.surface
                    )
                ) {
                    for (c in 0 until colCount) {
                        val v = row.getOrElse(c) { "" }
                        val align = table.alignments.getOrElse(c) { MyCodeMarkdownBlock.TableAlignment.LEADING }
                        Text(
                            text = buildInlineMarkdown(v, pal, 12.5.sp, baseColor = pal.textSecondary),
                            textAlign = align.toTextAlign(),
                            modifier = Modifier
                                .width(124.dp)
                                .padding(horizontal = 10.dp, vertical = 7.5.dp)
                        )
                    }
                }
                if (rIdx < table.rows.lastIndex) {
                    HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                }
            }
        }
    }
}

private fun MyCodeMarkdownBlock.TableAlignment.toTextAlign(): TextAlign = when (this) {
    MyCodeMarkdownBlock.TableAlignment.LEADING -> TextAlign.Start
    MyCodeMarkdownBlock.TableAlignment.CENTER -> TextAlign.Center
    MyCodeMarkdownBlock.TableAlignment.TRAILING -> TextAlign.End
}
