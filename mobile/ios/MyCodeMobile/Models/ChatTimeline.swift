public struct ChatTimelineEntry: Identifiable, Hashable, Codable, Sendable {
    public enum Content: Hashable, Codable, Sendable {
        case text(String)
        case activity([ToolCallRecord])
        case question(String)
    }

    public let id: String
    public let content: Content

    public init(id: String, content: Content) {
        self.id = id
        self.content = content
    }
}

extension ChatTurn {
    var latestActivityID: String? {
        timeline?.last(where: { entry in
            if case .activity = entry.content { return true }
            return false
        })?.id
    }

    var unplacedQuestions: [AgentQuestionnaire] {
        guard let questions, !questions.isEmpty else { return [] }
        let placedIDs: Set<String> = Set(timeline?.compactMap { entry in
            if case let .question(id) = entry.content { return id }
            return nil
        } ?? [])
        return questions.filter { !placedIDs.contains($0.id) }
    }
}

struct ActivityDisclosure {
    struct Group: Hashable {
        let turnID: String
        let entryID: String
    }

    // Keeping only explicit choices lets untouched groups follow the latest entry as it streams.
    private var overrides: [Group: Bool] = [:]

    func isExpanded(_ group: Group, latestID: String?) -> Bool {
        overrides[group] ?? (group.entryID == latestID)
    }

    mutating func toggle(_ group: Group, latestID: String?) {
        overrides[group] = !isExpanded(group, latestID: latestID)
    }
}
