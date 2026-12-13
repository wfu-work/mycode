import Foundation
import SwiftUI
import Testing
import XCTest
@testable import MyCodeMobile

struct ChatTimelineTests {
    @Test func markdownImageKeepsItsPosition() throws {
        let image = try JSONDecoder().decode(ChatImage.self, from: Data(#"{"id":"img","alt":"mock","markdown":"![mock](a.png)"}"#.utf8))
        let raw = "Before `![mock](a.png)`\n![mock](a.png)\nAfter"
        let blocks = MyCodeMarkdownParser.parse(raw, images: [image])
        #expect(blocks == [.paragraph("Before `![mock](a.png)`"), .image(image), .paragraph("After")])
        let escaped = #"\![mock](a.png)"#
        #expect(MyCodeMarkdownParser.parse(escaped, images: [image]) == [.paragraph(escaped)])
        let emptyAlt = ChatImage(id: "web", alt: "", url: URL(string: "https://example.test/sample"), markdown: "![](https://example.test/sample)")
        #expect(MyCodeMarkdownParser.parse("![](https://example.test/sample)", images: [emptyAlt]) == [.image(emptyAlt)])
    }

    @Test func remoteThreadKeepsItsOrderedChatTimeline() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [TimelineThreadStub.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let client = try LiveMyCodeServeClient(credentials: PairedHostCredentials(
            baseURL: "https://example.test", token: "mock-token", deviceID: "mock-device", hostName: "Mock host"
        ), session: session)

        let thread = try await client.fetchThread(id: "mock-thread")
        try #require(thread.messages.count == 3)
        let turn = try #require(thread.messages.first)
        let image = try #require(turn.images?.first)
        #expect(image.alt == "Mock preview")
        let data = try await client.fetchMessageImage(threadID: thread.id, messageID: turn.id, image: image)
        #expect(data == Data([1, 2, 3]))
        #expect(thread.messages[1].images == nil)
        let timeline = try #require(turn.timeline)
        try #require(timeline.map(\.id) == ["text-1", "group-1", "q-1", "text-2"])
        #expect(timeline.first?.content == .text("Starting."))
        #expect(timeline.last?.content == .text("Continuing."))
        #expect(timeline[2].content == .question("mock-in-place"))
        guard case let .activity(tools) = timeline[1].content else {
            Issue.record("Expected an activity group between prose and the question")
            return
        }
        try #require(tools.map(\.kind) == [.reasoning, .command, .edit, .status])
        #expect(tools.first?.output == "Check a mock input.")
        #expect(tools[1].failed == true)
        #expect(tools.last?.label == "Mock notice")
        let hook = try #require(tools.last)
        #expect(hook.hookName == "MockEvent")
        #expect(tools.first?.hookName == nil)
        let rows = [hook, hook, tools[0], hook].groupedHookRuns()
        #expect(rows.map(\.count) == [2, 1, 1])
        #expect(rows.first?.last?.output == "Mock notice detail")
        #expect(turn.unplacedQuestions.map(\.id) == ["mock-unplaced"])

        let legacy = thread.messages[1]
        #expect(legacy.timeline == nil)
        #expect(legacy.tools.first?.output == "Mock output")
        #expect(legacy.assistantProse == "Old transcript")
        #expect(thread.messages.last?.timeline?.isEmpty == true)
        #expect(thread.messages.last?.assistantProse == "Empty timeline")
    }

    @Test func latestActivityDefaultMovesWhileManualChoicesPersist() {
        let step = ToolCallRecord(id: "step-1", kind: .command, label: "test", durationText: "1s", output: "Mock output")
        var turn = ChatTurn(id: "turn-1", role: .assistant, text: "", timeline: [
            ChatTimelineEntry(id: "group-1", content: .activity([step])),
            ChatTimelineEntry(id: "text-1", content: .text("Next step.")),
            ChatTimelineEntry(id: "group-2", content: .activity([step])),
            ChatTimelineEntry(id: "text-2", content: .text("Continuing."))
        ])
        let first = ActivityDisclosure.Group(turnID: turn.id, entryID: "group-1")
        let second = ActivityDisclosure.Group(turnID: turn.id, entryID: "group-2")
        var disclosure = ActivityDisclosure()

        #expect(!disclosure.isExpanded(first, latestID: turn.latestActivityID))
        #expect(disclosure.isExpanded(second, latestID: turn.latestActivityID))
        disclosure.toggle(first, latestID: turn.latestActivityID)
        disclosure.toggle(second, latestID: turn.latestActivityID)
        #expect(disclosure.isExpanded(first, latestID: turn.latestActivityID))
        #expect(!disclosure.isExpanded(second, latestID: turn.latestActivityID))

        turn.timeline?[3] = ChatTimelineEntry(id: "text-2", content: .text("Continuing with revisions."))
        #expect(!disclosure.isExpanded(second, latestID: turn.latestActivityID))

        turn.timeline?.append(ChatTimelineEntry(id: "group-3", content: .activity([step])))
        let third = ActivityDisclosure.Group(turnID: turn.id, entryID: "group-3")
        let otherTurn = ActivityDisclosure.Group(turnID: "turn-2", entryID: "group-1")
        #expect(disclosure.isExpanded(first, latestID: turn.latestActivityID))
        #expect(!disclosure.isExpanded(second, latestID: turn.latestActivityID))
        #expect(disclosure.isExpanded(third, latestID: turn.latestActivityID))
        #expect(!ActivityDisclosure().isExpanded(second, latestID: turn.latestActivityID))
        #expect(!disclosure.isExpanded(otherTurn, latestID: "group-2"))
    }
}

private final class TimelineThreadStub: URLProtocol {
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        if let url = request.url,
           url.path == "/api/v1/threads/mock-thread/messages/turn-1/images/mock-image",
           request.value(forHTTPHeaderField: "Authorization") == "Bearer mock-token" {
            let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: ["Content-Type": "image/png"])!
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: Data([1, 2, 3]))
            client?.urlProtocolDidFinishLoading(self)
            return
        }
        guard let url = request.url, url.path == "/api/v1/threads/mock-thread" else {
            client?.urlProtocol(self, didFailWithError: URLError(.resourceUnavailable))
            return
        }
        let json = """
        {
          "id":"mock-thread","repo_name":"mock-repo","title":"Mock thread","snippet":"Starting",
          "branch":"test","base_branch":"main","provider":"codex","model":"Mock agent","status":"waiting",
          "added":0,"deleted":0,"messages":[
            {"id":"turn-1","role":"assistant","text":"Legacy transcript","is_streaming":true,"images":[{"id":"mock-image","alt":"Mock preview"}],
             "timeline":[
               {"id":"text-1","kind":"text","text":"Starting."},
               {"id":"group-1","kind":"activity","tools":[
                 {"id":"step-1","kind":"reasoning","label":"","duration_text":"","is_running":false,"output":"Check a mock input."},
                 {"id":"step-2","kind":"command","label":"test","duration_text":"1s","is_running":false,"output":"Mock failure","failed":true},
                 {"id":"step-3","kind":"delete","label":"mock.txt","duration_text":"1s","is_running":false,"output":""},
                 {"id":"step-4","kind":"status","label":"Mock notice","hook_name":"MockEvent","duration_text":"","is_running":false,"output":"Mock notice detail"}
               ]},
               {"id":"q-1","kind":"question","question_id":"mock-in-place"},
               {"id":"text-2","kind":"text","text":"Continuing."}
             ],"questions":[
               {"id":"mock-in-place","can_cancel":true,"before_text":"Starting.","after_text":"Continuing.","items":[]},
               {"id":"mock-unplaced","can_cancel":true,"items":[]}
             ]},
            {"id":"turn-2","role":"assistant","text":"Old transcript","tools":[
              {"id":"step-1","kind":"read","label":"mock.txt","duration_text":"1s","is_running":false,"output":"Mock output"}
            ]},
            {"id":"turn-3","role":"assistant","text":"Empty timeline","timeline":[]}
          ]
        }
        """
        let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: nil, headerFields: nil)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Data(json.utf8))
        client?.urlProtocolDidFinishLoading(self)
    }

    override func stopLoading() {}
}

@MainActor
final class MarkdownPreviewTests: XCTestCase {
    func testVisibleImageWithoutAltRequestsPreview() async throws {
        let loaded = expectation(description: "Preview requested")
        let image = ChatImage(id: "mock", alt: "", url: nil, markdown: "![](mock.png)")
        let blocks = MyCodeMarkdownParser.parse("Before\n![](mock.png)\nAfter", images: [image])
        let view = ScrollView {
            MyCodeMarkdownView(blocks: blocks, compact: false) { _ in
                loaded.fulfill()
                return nil
            }
        }
        let controller = UIHostingController(rootView: view)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = controller
        window.isHidden = false
        defer { window.isHidden = true }
        await fulfillment(of: [loaded], timeout: 4)
    }
}
