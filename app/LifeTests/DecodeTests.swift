// One decode test per hub response type the app reads. The JSON is written by
// hand from shared/api.md — never captured from the live hub, so it holds no
// personal data and stays a statement of the contract, not of one day's
// state. Each test asserts a few fields, enough to catch
// a renamed key or a type that drifted from api.md.
import XCTest
@testable import Life

final class DecodeTests: XCTestCase {
    private func decode<T: Decodable>(_ type: T.Type, _ json: String) throws -> T {
        try HubClient.decoder().decode(T.self, from: Data(json.utf8))
    }

    func testBoard() throws {
        let b = try decode(Board.self, """
        {"surface":"mobile","count":3,"working":1,
         "calendar":[],
         "sessions":[{"id":"t-1a2b3c4d","title":"Plan lunches","n":2,"first":"ask-1a2b3c4d","running":false,"actions":[],
           "asks":[{"id":"ask-1a2b3c4d","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:00:00Z","thread_id":"t-1a2b3c4d",
                    "title":"Pick a day","detail":"Mon or Tue?","kind":"decision","verb":"decide","surface":"any","state":"open","check_hint":"","thread_running":true}],
           "steps":[]}],
         "for_you":{"t-1a2b3c4d":2},"first":{"t-1a2b3c4d":"ask-1a2b3c4d"},"todo":{"t-1a2b3c4d":"Pick a day"},
         "headings":[{"key":"your_turn","label":"Your turn","count":"2 in 1 session · 1 working","n":1,"show":0},
                     {"key":"recent","label":"Recent","count":"40 of 42","n":42,"show":40}],
         "section":{"t-1a2b3c4d":"your_turn"},
         "pills":{"t-1a2b3c4d":[{"word":"2 for you","tone":"needs"}]},
         "badges":{"your_turn":3,"calendar":0,"recs":4}}
        """)
        XCTAssertEqual(b.headings?.last?.show, 40)
        XCTAssertEqual(b.section?["t-1a2b3c4d"], "your_turn")
        XCTAssertEqual(b.pills?["t-1a2b3c4d"]?.first, Pill(word: "2 for you", tone: "needs"))
        XCTAssertEqual(b.count, 3)
        XCTAssertEqual(b.first["t-1a2b3c4d"], "ask-1a2b3c4d")
        XCTAssertEqual(b.badges.recs, 4)
        XCTAssertEqual(b.forYou["t-1a2b3c4d"], 2)
        XCTAssertEqual(b.todo?["t-1a2b3c4d"], "Pick a day")
        // The bundle is decoded now: a row draws one cell per card.
        let s = try XCTUnwrap(b.sessions?.first)
        XCTAssertEqual(s.first, "ask-1a2b3c4d")
        XCTAssertEqual(s.asks.first?.title, "Pick a day")
        let cells = SessionCell.cells(s)
        XCTAssertEqual(cells.map(\.verb), ["decide"])
    }

    /// The cells a session row draws are the console's `sessionCards`, rule
    /// for rule: approvals first (verb "approve"), then asks with the verb of
    /// their kind, and the owner's dated steps last. No body line under the
    /// title: the title says what it wants.
    func testSessionCells() throws {
        let s = try decode(BoardSession.self, """
        {"id":"t-1","title":"Ship it","n":3,"first":"20260923-120000-ab","running":false,
         "actions":[{"id":"20260923-120000-ab","created_at":"2026-09-23T12:00:00Z","updated_at":"2026-09-23T12:00:00Z","project":"life","kind":"commit",
                     "title":"Commit the build","detail":"Two files.","gated":true,"exec_type":"shell","state":"proposed"}],
         "asks":[{"id":"ask-r","created_at":"2026-09-23T12:00:00Z","updated_at":"2026-09-23T12:00:00Z","thread_id":"t-1","title":"The plants are watered",
                  "detail":"The plants are watered\\nEvery Wednesday, 09:00.","kind":"read","verb":"read","surface":"any","state":"open","check_hint":""},
                 {"id":"ask-i","created_at":"2026-09-23T12:00:00Z","updated_at":"2026-09-23T12:00:00Z","thread_id":"t-1","title":"Install app build 1194 (tap the link)",
                  "detail":"What changed: rows.","kind":"install","verb":"install","surface":"mobile","state":"open","check_hint":""}],
         "steps":[{"id":"ask-s","created_at":"2026-09-23T12:00:00Z","updated_at":"2026-09-23T12:00:00Z","thread_id":"t-1","title":"Water the plants",
                   "detail":"","kind":"physical","verb":"do","surface":"any","state":"open","check_hint":"","cal_id":"cal-1","cal_day":"2026-09-23"}]}
        """)
        let cells = SessionCell.cells(s)
        XCTAssertEqual(cells.map(\.id), ["20260923-120000-ab", "ask-r", "ask-i", "ask-s"])
        XCTAssertEqual(cells.map(\.verb), ["approve", "read", "install", "do"])
        XCTAssertEqual(cells.map(\.tone), ["needs", "read", "install", "needs"])
        XCTAssertEqual(cells.map(\.step), [false, false, false, true])
    }

    /// A read card's Read closes it; its Respond leaves it open and needs words.
    @MainActor func testReadCardRespondKeepsItOpen() throws {
        let a = try decode(Ask.self, """
        {"id":"ask-1a2b3c4d","created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:00:00Z",
         "thread_id":"t-1a2b3c4d","title":"The storage bill doubled","detail":"","kind":"read","surface":"any",
         "state":"open","check_hint":"","thread_running":false,
         "outcomes":[{"value":"done","label":"Read"},{"value":"","label":"Respond"}]}
        """)
        XCTAssertEqual(RespondSubject(ask: a).outcomes.map(\.label), ["Read", "Respond"])
        let read = RespondModel(RespondSubject(ask: a, first: "done")), respond = RespondModel(RespondSubject(ask: a))
        XCTAssertTrue(read.outcome.closes && read.allowEmpty)
        XCTAssertEqual(respond.outcome.label, "Respond")
        XCTAssertFalse(respond.outcome.closes || respond.allowEmpty)
        XCTAssertTrue(respond.explain.contains("stays open"))
    }

    func testLinks() throws {
        let l = try decode(LinkList.self, """
        {"links":[{"name":"planner","title":"Planner"}]}
        """)
        XCTAssertEqual(l.links, [HubLink(name: "planner", title: "Planner")])
        XCTAssertEqual(l.links.first?.id, "planner")
    }

    /// The lights link's flag, and the other hub's bulbs, plugs and days as
    /// its guest door shapes them (shared/api.md, "Lights through a link").
    func testLights() throws {
        let l = try decode(LinkList.self, """
        {"links":[{"name":"home","title":"Home","lights":true},{"name":"planner","title":"Planner"}]}
        """)
        XCTAssertEqual(l.links.first { $0.lights == true }?.name, "home")
        let b = try decode(LightsList.self, """
        {"bulbs":[{"name":"Lamp","room":"Bedroom","online":true,"on":true,"dimming":40,"color":"#ff8800"},{"name":"Porch","online":false}],"colors":["red","blue"]}
        """)
        XCTAssertEqual(b.bulbs?.map(\.name), ["Lamp", "Porch"])
        XCTAssertEqual(b.bulbs?.first?.dimming, 40)
        // As the other hub really sends one: a scene id and its word, fields
        // the app does not use, and a field of an odd shape dropped alone.
        let s = try decode(LightsList.self, """
        {"bulbs":[{"mac":"a8bb50000001","addr":"10.0.0.9","name":"Desk","online":true,"on":true,"dimming":60,"scene":11,"scene_name":"warm white","seen":"2026-12-13T20:51:00Z","temp":"warm"}]}
        """)
        XCTAssertEqual(s.bulbs?.first?.scene, 11)
        XCTAssertEqual(s.bulbs?.first?.scene_name, "warm white")
        XCTAssertNil(s.bulbs?.first?.temp)
        XCTAssertEqual(s.bulbs?.first?.dimming, 60)
        let p = try decode(PlugsList.self, #"{"plugs":[{"name":"Heater","room":"Living room","online":true,"on":false}]}"#)
        XCTAssertEqual(p.plugs?.first?.on, false)
        let d = try decode(LightDays.self, """
        {"schedules":[{"which":"Heater","slots":[{"from":"17:00","to":"23:00","power":"on"}]},
                      {"which":"Bathroom","slots":[{"days":"mon-fri","from":"09:00","to":"10:00","scene":"ocean","speed":150}]}]}
        """)
        XCTAssertEqual(d.schedules?.map(\.which), ["Heater", "Bathroom"])
        XCTAssertEqual(d.schedules?.last?.slots.first?.speed, 150)
        let r = try decode(LightResults.self, #"{"results":[{"name":"Lamp","ok":false,"error":"offline"}]}"#)
        XCTAssertEqual(r.results?.first?.error, "offline")
    }

    /// The cats link's flag, and the other hub's robots and cats as its guest
    /// door shapes them (shared/api.md, "Cats through a link"): optional
    /// fields may be missing, and a field of an odd shape is dropped alone.
    func testCats() throws {
        let l = try decode(LinkList.self, """
        {"links":[{"name":"home","title":"Home","lights":true,"cats":true},{"name":"planner","title":"Planner"}]}
        """)
        XCTAssertEqual(l.links.first { $0.cats == true }?.name, "home")
        XCTAssertNil(l.links.last?.cats)
        let c = try decode(CatsReport.self, """
        {"configured":true,"rows":184,"last":"2026-12-20T08:00:00Z",
         "robots":[{"serial":"R1-0001","name":"Hall box","model":"R1","online":true,"state":"ready","litter_pct":72.5,"drawer_pct":88,
                    "drawer_full":true,"hopper_status":"enabled","clean_cycles":1310,"at":"2026-12-20T08:00:00.482Z","visits":55,"days":10,"visits_per_day":5.5,
                    "weights":[{"at":"2026-12-20T07:40:00Z","pounds":9.42,"pet":"p1"}]},
                   {"serial":"R1-0002","name":"Upstairs","model":"R1","online":false,"state":"offline","litter_pct":50,"drawer_pct":10,"clean_cycles":"many","at":"2026-12-19T08:00:00Z"}],
         "cats":[{"pet":"p1","name":"Mochi","visits":34,"visits_per_day":3.4,"pounds":9.42,"last_visit":"2026-12-20T07:40:00Z","days":[{"day":"2026-12-19","visits":3},{"day":"2026-12-20","visits":4}]},
                 {"pet":"p2","name":"Pepper","visits":21,"visits_per_day":2.1,"last_visit":"2026-12-20T05:00:00Z","days":[]}]}
        """)
        XCTAssertEqual(c.configured, true)
        XCTAssertEqual(c.rows, 184)
        XCTAssertNotNil(c.last)
        XCTAssertEqual(c.robots?.map(\.name), ["Hall box", "Upstairs"])
        XCTAssertEqual(c.robots?.first?.litter_pct, 72.5)
        XCTAssertEqual(c.robots?.first?.drawer_full, true)
        XCTAssertNotNil(c.robots?.first?.at, "a time with fractional seconds decodes")
        XCTAssertEqual(c.robots?.first?.weights?.first?.pounds, 9.42)
        XCTAssertNil(c.robots?.last?.clean_cycles)
        XCTAssertNil(c.robots?.last?.drawer_full)
        XCTAssertEqual(c.cats?.map(\.name), ["Mochi", "Pepper"])
        XCTAssertEqual(c.cats?.first?.days?.last?.visits, 4)
        XCTAssertNil(c.cats?.last?.pounds)
        let none = try decode(CatsReport.self, #"{"configured":false,"rows":0}"#)
        XCTAssertEqual(none.configured, false)
        XCTAssertNil(none.cats)
    }

    func testLinkChat() throws {
        let c = try decode(LinkChat.self, """
        {"messages":[{"id":4,"ts":"2026-11-29T14:00:00Z","from":"them","text":"The call is at 2."},
                     {"id":5,"ts":"2026-11-29T14:01:30.25Z","from":"you","text":"See you then."}],
         "cards":[{"key":"k1","title":"Pick a venue","say":"Two are open.","day":"2026-12-14"},{"title":"Send the count","say":""},{"key":"k3","title":"Bring the list","day":"2026-12-20"}]}
        """)
        XCTAssertEqual(c.messages.map(\.id), [4, 5])
        XCTAssertEqual(c.messages.map(\.mine), [false, true])
        XCTAssertEqual(c.messages.first?.text, "The call is at 2.")
        XCTAssertEqual(c.cards?.first?.day, "2026-12-14")
        XCTAssertEqual(c.cards?.first?.key, "k1")
        XCTAssertNil(c.cards?[1].day)
        XCTAssertEqual(c.cards?[1].say, "")
        // A card with no spoken line leaves "say" out, and the chat still reads.
        XCTAssertNil(c.cards?.last?.say)
        XCTAssertNil(c.cards?.first?.closeLabel, "no close, no button")
    }

    /// A card that carries close gets its one button, only with its key and a
    /// verb this app knows.
    func testLinkCardClose() throws {
        let c = try decode(LinkChat.self, """
        {"messages":[],
         "cards":[{"key":"k1","title":"Bring the list","close":"done"},{"key":"k2","title":"The menu is set","close":"read"},
                  {"title":"No key","close":"done"},{"key":"k4","title":"Odd one","close":"approve"}]}
        """)
        XCTAssertEqual(c.cards?.map(\.close), ["done", "read", "done", "approve"])
        XCTAssertEqual(c.cards?.map(\.closeLabel), ["Done", "Read it", nil, nil])
    }

    /// A hub that shows its guest no cards leaves the key out.
    func testLinkChatNoCards() throws {
        let c = try decode(LinkChat.self, """
        {"messages":[{"id":1,"ts":"2026-11-29T14:00:00Z","from":"them","text":"The call is at 2."}]}
        """)
        XCTAssertNil(c.cards)
        XCTAssertEqual(c.messages.count, 1)
    }

    /// His sent pictures are filed under the first of his messages after the
    /// send with the same words, never under theirs or an older one of his,
    /// and survive a save and load.
    func testLinkPicturesClaim() throws {
        let t = Date()
        var s = LinkPictures.Store()
        s.sent(after: 2, text: "", thumbs: [Data([1])])
        s.sent(after: 2, text: "The room", thumbs: [Data([2]), Data([3])])
        XCTAssertFalse(s.claim([LinkMessage(id: 1, ts: t, from: "you", text: "")]))
        let msgs = [LinkMessage(id: 1, ts: t, from: "you", text: ""), LinkMessage(id: 3, ts: t, from: "them", text: ""),
                    LinkMessage(id: 4, ts: t, from: "you", text: "The room "), LinkMessage(id: 5, ts: t, from: "you", text: "")]
        XCTAssertTrue(s.claim(msgs))
        XCTAssertEqual(s.pictures(5), [Data([1])])
        XCTAssertEqual(s.pictures(4), [Data([2]), Data([3])])
        XCTAssertEqual(s.pictures(1), [])
        XCTAssertTrue(s.waiting.isEmpty)
        let back = try JSONDecoder().decode(LinkPictures.Store.self, from: JSONEncoder().encode(s))
        XCTAssertEqual(back.pictures(4).count, 2)
    }

    func testAsk() throws {
        let a = try decode(Ask.self, """
        {"id":"ask-1a2b3c4d","created_at":"2026-08-26T09:00:00.123456Z","updated_at":"2026-08-26T09:05:00Z",
         "thread_id":"t-1a2b3c4d","thread_title":"Plan lunches","run_id":"r1","message_id":7,"goal_id":"g-health",
         "title":"Install app build 402","detail":"Link: itms-services://?action=download-manifest&url=https://hub.example/ota/manifest.plist",
         "kind":"physical","surface":"mobile","state":"open","check_hint":"","thread_running":true,
         "cal_id":"cal-1a2b3c4d","cal_day":"2026-08-26","url":"https://hub.example/a/tok/ask-1a2b3c4d",
         "outcomes":[{"value":"","label":"Reply"},{"value":"done","label":"I did this"},{"value":"wont","label":"Won't do"}]}
        """)
        XCTAssertEqual(a.message_id, 7)
        XCTAssertEqual(a.outcomes?.count, 3)
        XCTAssertEqual(RespondSubject(ask: a).outcomes.map(\.label), ["Reply", "I did this", "Won't do"])
        XCTAssertEqual(a.phoneLink?.scheme, "itms-services")
        XCTAssertTrue(a.fromCalendar)
    }

    /// The install link arrives in every shape sessions actually write — bare
    /// URL, markdown [text](url) (the house rule is links-not-text), OTA page
    /// instead of manifest — and each must still make the red Install button.
    /// A markdown link once rendered as a generic card.
    func testInstallLinkShapes() throws {
        func ask(_ detail: String, kind: String = "install") throws -> Ask {
            let d = String(data: try JSONEncoder().encode(detail), encoding: .utf8)!
            return try decode(Ask.self, """
            {"id":"ask-1a2b3c4d","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:00:00Z",
             "thread_id":"t-1a2b3c4d","title":"Install app build 808 (tap the link)",
             "detail":\(d),
             "kind":"\(kind)","surface":"mobile","state":"open","check_hint":"","thread_running":true}
            """)
        }
        let markdown = try ask("What changed, in prose.\n\n[Install build 808](https://hub.example:8443/ota/tok/install.html)")
        XCTAssertEqual(markdown.phoneLink?.scheme, "itms-services")
        XCTAssertTrue(markdown.phoneLink?.absoluteString.contains("manifest") ?? false)
        XCTAssertEqual(markdown.detailWithoutLinks, "What changed, in prose.")
        let bare = try ask("What changed, in prose.\n\nhttps://hub.example:8443/ota/tok/install.html")
        XCTAssertEqual(bare.phoneLink?.scheme, "itms-services")
        XCTAssertEqual(bare.detailWithoutLinks, "What changed, in prose.")
        // A fenced block is text the owner copies: its links stay (otherwise
        // a copy box of links arrives empty), install card or not.
        let fenced = "Tap Copy.\n\n```\nhttps://x.com/a\nhttps://x.com/b\n```"
        XCTAssertEqual(try ask(fenced).detailWithoutLinks, fenced)
        XCTAssertEqual(Ask.detailWithoutLinks(fenced), fenced)
        // Only the install card draws a link button: any other kind keeps
        // its links in the text, or they are visible nowhere.
        let list = "See https://x.com/a\n\n- [b](https://x.com/b)"
        XCTAssertEqual(try ask(list, kind: "read").detailWithoutLinks, list)
        // A console route stays buttonless even when written as markdown.
        let console = try ask("Look at [Money](https://hub.example:8443/#/money) later.")
        XCTAssertNil(console.phoneLink)
    }

    func testActionWithEvents() throws {
        let a = try decode(Action.self, """
        {"id":"act-1a2b3c4d","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:02:00Z","project":"life",
         "kind":"commit","title":"git commit","detail":"one plain commit","gated":true,"exec_type":"shell","state":"approved",
         "decided_at":"2026-08-26T09:02:00Z","decided_via":"app","thread_id":"t-1a2b3c4d","note":"ok",
         "events":[{"id":1,"action_id":"act-1a2b3c4d","ts":"2026-08-26T09:00:00Z","event":"proposed","actor":"claude:thread:t-1a2b3c4d"},
                   {"id":2,"action_id":"act-1a2b3c4d","ts":"2026-08-26T09:02:00Z","event":"approved","actor":"app","note":"ok"}]}
        """)
        XCTAssertEqual(a.state, "approved")
        XCTAssertEqual(a.events?.count, 2)
        XCTAssertEqual(a.events?.last?.actor, "app")
        XCTAssertNotNil(a.events?.first?.time)
    }

    func testThread() throws {
        let t = try decode(Thread.self, """
        {"id":"t-1a2b3c4d","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:30:00Z","title":"Plan lunches",
         "project":"life","goal_id":"g-health","status":"running","schedule":"daily@08:00","schedule_prompt":"check the fridge",
         "last_run_at":"2026-08-26T09:00:00Z","next_run_at":"2026-08-27T08:00:00-04:00","unread":1,
         "cost_usd":1.25,"cost_by_model":[{"model":"claude-opus-5","cost_usd":1.25}],
         "tokens":12000,"tokens_in":1000,"tokens_out":500,"tokens_cache_read":10000,"tokens_cache_write":500,
         "last_message":"Working on it","last_message_at":"2026-08-26T09:30:00Z","last_message_kind":"message",
         "activity":"reading the fridge list","needs_you":0,"model":"claude-fable-5[1m]",
         "model_label":"fable 5","schedule_label":"daily 08:00","pill":{"word":"running","tone":"running"}}
        """)
        XCTAssertEqual(t.schedule_label, "daily 08:00")
        XCTAssertEqual(t.pill?.tone, "running")
        XCTAssertEqual(t.status, "running")
        XCTAssertEqual(t.cost_usd, 1.25, accuracy: 0.001)
        XCTAssertEqual(t.cost_by_model?.first?.label, "Opus 5")
        XCTAssertEqual(t.modelShort, "fable 5")
        XCTAssertNotNil(t.next_run_at)
    }

    /// The Sessions list's one status per person (SideStatus, the console's
    /// statusOf/pillOf): the place is the base status, the pill is the card
    /// being said, else Working while the turn runs, except over an install.
    @MainActor func testSideStatus() throws {
        func person(_ id: String, _ status: String) throws -> Life.Thread {
            try decode(Life.Thread.self, """
            {"id":"\(id)","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:30:00Z","title":"\(id)",
             "project":"life","status":"\(status)","schedule":"","schedule_prompt":"","unread":0,"cost_usd":0,"needs_you":0,
             "tokens":0,"tokens_in":0,"tokens_out":0,"tokens_cache_read":0,"tokens_cache_write":0,
             "last_message":"","last_message_kind":"message","model":"claude-opus-5","role":"Planner"}
            """)
        }
        let b = try decode(Board.self, """
        {"surface":"mobile","count":1,"working":2,"calendar":[],
         "sessions":[{"id":"busy","title":"busy","n":1,"first":"ask-1","running":true,"actions":[],
           "asks":[{"id":"ask-1","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:00:00Z","thread_id":"busy",
                    "title":"Pick a day","detail":"","kind":"decision","verb":"decide","surface":"any","state":"open","check_hint":""}],"steps":[]},
           {"id":"reader","title":"reader","n":1,"first":"ask-2","running":false,"actions":[],
           "asks":[{"id":"ask-2","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:00:00Z","thread_id":"reader",
                    "title":"The draft is up","detail":"","kind":"read","verb":"read","surface":"any","state":"open","check_hint":""}],"steps":[]},
           {"id":"fixer","title":"fixer","n":1,"first":"ask-3","running":true,"actions":[],
           "asks":[{"id":"ask-3","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:00:00Z","thread_id":"fixer",
                    "title":"Install the build","detail":"","kind":"install","verb":"install","surface":"any","state":"open","check_hint":""}],"steps":[]}],
         "for_you":{"busy":1},"first":{},
         "section":{"busy":"working","worker":"working","lead":"working"},"home":{"busy":"lead"},
         "pills":{"talker":[{"word":"speaking","tone":"speaking"}],"queued":[{"word":"waiting to speak","tone":"waiting"}]},
         "badges":{"your_turn":1,"calendar":0,"recs":0}}
        """)
        let busy = try person("busy", "running")
        XCTAssertEqual(SideStatus.base(busy, board: b, recs: 0), .turn)
        XCTAssertEqual(SideStatus.of(busy, board: b, recs: 0), .work)
        // A sub-session's decision makes its person's row Your turn, over
        // the hub's rollup of Working.
        XCTAssertEqual(SideStatus.of(try person("lead", "idle"), board: b, recs: 0), .turn)
        // Speaking is the pill only: the place stays the base's (Working here).
        let talker = try person("talker", "running")
        XCTAssertEqual(SideStatus.of(talker, board: b, recs: 0), .speak)
        XCTAssertEqual(SideStatus.base(talker, board: b, recs: 0), .work)
        // Waiting with nothing else is no row: an idle pair wearing the pill.
        let queued = try person("queued", "idle")
        XCTAssertNil(SideStatus.of(queued, board: b, recs: 0))
        XCTAssertEqual(SideStatus.audio(queued, board: b), .wait)
        // An install card is its own status, and Working never covers it.
        XCTAssertEqual(SideStatus.of(try person("fixer", "running"), board: b, recs: 0), .install)
        XCTAssertEqual(SideStatus.of(try person("reader", "idle"), board: b, recs: 0), .read)
        XCTAssertEqual(SideStatus.of(try person("worker", "running"), board: b, recs: 0), .work)
        XCTAssertEqual(SideStatus.of(try person("quiet", "idle"), board: b, recs: 2), .recs)
        XCTAssertNil(SideStatus.of(try person("quiet", "idle"), board: b, recs: 0))
        // Recs sit under the reads, over Working.
        XCTAssertEqual([SideStatus.todo, .work, .recs, .turn, .install, .read].sorted(), [.install, .turn, .read, .recs, .work, .todo])
        // But a person's running session is their row over an idle one
        // wearing their recs.
        XCTAssertLessThan(SideStatus.work.pick, SideStatus.recs.pick)
        XCTAssertLessThan(SideStatus.recs.pick, SideStatus.todo.pick)
        XCTAssertEqual(SideStatus.wait.word, "Waiting")
        XCTAssertEqual(SideStatus.recs.word, "Idle")
    }

    func testCalendarView() throws {
        let v = try decode(CalView.self, """
        {"from":"2026-08-26","to":"2026-10-25","today":"2026-08-26",
         "anytime":[{"id":"ask-1a2b3c4d","day":"","kind":"ask","title":"Pick a day","state":"open","actor":"claude:thread:t-1a2b3c4d","ref":"ask:ask-1a2b3c4d","open":true}],
         "overdue":[],
         "soon":[{"id":"cal-3c4d5e6f","day":"2026-08-20","at":"16:21","kind":"owner","title":"Book the string quartet","state":"scheduled","soon":true,"actor":"claude:thread:t-1a2b3c4d","ref":"cal:cal-3c4d5e6f","lane":"mine","open":true,"item":true,"move":"item","kind_label":"do soon"}],
         "days":[{"day":"2026-08-27","entries":[
           {"id":"cal-1a2b3c4d","day":"2026-08-27","at":"09:00","kind":"owner","title":"Buy the tranche","detail":"5 shares","state":"scheduled","goal_id":"g-money","repeat":"weekly","actor":"owner","ref":"cal:cal-1a2b3c4d","lane":"mine","open":true,"item":true,"move":"item","kind_label":"your step"},
           {"id":"rec-1a2b3c4d","day":"2026-08-27","kind":"rec","title":"Try the standing desk","state":"deferred","actor":"claude:thread:t-1a2b3c4d","ref":"rec:rec-1a2b3c4d","lane":"recs","why":"A recommendation sits at the minute it was filed (dark) or answered (light) — nothing moves it.","kind_label":"check back"},
           {"id":"act-1a2b3c4d","day":"2026-08-27","kind":"action","title":"git commit","state":"proposed","actor":"claude:thread:t-1a2b3c4d","ref":"action:act-1a2b3c4d","lane":"mine","kind_label":"action"},
           {"id":"cal-2b3c4d5e","day":"2026-08-27","kind":"note","title":"Old reminder","state":"dismissed","ref":"cal:cal-2b3c4d5e","lane":"mine","closed":true,"item":true,"why":"Already dismissed — reopen it first.","kind_label":"reminder"},
           {"id":"run:t-1a2b3c4d:1","day":"2026-08-27","at":"08:00","kind":"run","title":"Plan lunches","state":"scheduled","thread_id":"t-1a2b3c4d","actor":"claude:thread:t-1a2b3c4d","ref":"thread:t-1a2b3c4d"}]}]}
        """)
        XCTAssertEqual(v.days.first?.entries.count, 5)
        // A do-soon to-do: no due day, the day it was added, the owner's words close
        // it on the hub when no session is behind it.
        let todo = v.soon?.first
        XCTAssertEqual(todo.map(CalKind.label), "do soon")
        XCTAssertEqual(todo.map(calWhenShort), "added Aug 20")
        XCTAssertTrue(todo?.isLoneTodo ?? false)
        XCTAssertNil(todo?.overdue)
        // The hub's stamps drive lane, closed, drag and the kind's word.
        let step = v.days.first?.entries.first
        XCTAssertEqual(step.map { CalCals.of($0).key }, "mine")
        XCTAssertEqual(step.map(calMovable), .item)
        XCTAssertEqual(step.map(CalKind.label), "your step")
        let note = v.days.first?.entries.first { $0.kind == "note" }
        XCTAssertTrue(note?.isClosed ?? false)
        XCTAssertEqual(note.map(calMovable), CalMove.none)
        XCTAssertEqual(note.map(calWhyStuck), "Already dismissed — reopen it first.")
        let rec = v.days.first?.entries.first { $0.kind == "rec" }
        XCTAssertEqual(rec.map { CalCals.of($0).key }, "recs")
        XCTAssertEqual(rec?.refKind, "rec")
        XCTAssertEqual(rec?.refID, "rec-1a2b3c4d")
        XCTAssertEqual(v.days.first?.entries.first?.`repeat`, "weekly")
        XCTAssertTrue(v.days.first?.entries.first?.isItem ?? false)
        // A proposed action and a deferred rec are neither the owner's to swipe
        // (isOpen) nor finished (isClosed): the agenda must not draw either
        // with the done check.
        let act = v.days.first?.entries.first { $0.kind == "action" }
        XCTAssertFalse(act?.isOpen ?? true)
        XCTAssertFalse(act?.isClosed ?? true)
        XCTAssertFalse(rec?.isClosed ?? true)
        XCTAssertTrue(v.days.first?.entries.first?.isOpen ?? false)
    }

    /// A won't-do row closed before its day is a cancellation (hub `cancelled`):
    /// `forThisDevice` drops it from every list once; a skip on the day (no
    /// stamp) stays the struck row.
    func testCancelledRowIsPruned() throws {
        let v = try decode(CalView.self, """
        {"from":"2026-10-19","to":"2026-10-25","today":"2026-10-19",
         "anytime":[],
         "overdue":[{"id":"cal-x","day":"2026-10-21","kind":"owner","title":"Movies","state":"dismissed","ref":"cal:cal-x","lane":"mine","closed":true,"mark":"wont","item":true,"kind_label":"your step","cancelled":true}],
         "due":[{"id":"cal-y","day":"2026-10-19","kind":"owner","title":"Haircut","state":"dismissed","ref":"cal:cal-y","lane":"mine","closed":true,"mark":"wont","item":true,"kind_label":"your step"}],
         "days":[{"day":"2026-10-21","entries":[
           {"id":"cal-x","day":"2026-10-21","kind":"owner","title":"Movies","state":"dismissed","ref":"cal:cal-x","lane":"mine","closed":true,"mark":"wont","item":true,"kind_label":"your step","cancelled":true},
           {"id":"cal-y","day":"2026-10-19","kind":"owner","title":"Haircut","state":"dismissed","ref":"cal:cal-y","lane":"mine","closed":true,"mark":"wont","item":true,"kind_label":"your step"}]}]}
        """)
        XCTAssertEqual(v.days.first?.entries.count, 2)
        let d = v.forThisDevice
        XCTAssertEqual(d.overdue.map(\.id), [])
        XCTAssertEqual(d.due?.map(\.id), ["cal-y"])
        XCTAssertEqual(d.days.first?.entries.map(\.id), ["cal-y"])
    }

    func testRec() throws {
        let r = try decode(Rec.self, """
        {"id":"rec-1a2b3c4d","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:00:00Z","title":"Try the standing desk",
         "detail":"Because…","goal_id":"g-health","thread_id":"t-1a2b3c4d","source":"claude:thread:t-1a2b3c4d","domain":"health","kind":"buy",
         "cost_cents":29900,"cost_period":"","effort":"low","confidence":70,"because":"you sit all day","expect":"less back pain",
         "act_by":"2026-09-30","review_on":"2026-09-26","status":"proposed","open":true,"outcome":"","model":"claude-fable-5[1m]",
         "cost_label":"$299 one-off","days_left":16,"dates_label":"act by Sep 30 (16d) · review Sep 26"}
        """)
        XCTAssertEqual(r.costLabel, "$299 one-off")
        XCTAssertEqual(r.days_left, 16)
        XCTAssertEqual(recDates(r), "act by Sep 30 (16d) · review Sep 26")
        XCTAssertEqual(r.modelShort, "fable 5")
        XCTAssertTrue(r.isOpen)
    }

    /// Go's zero time is "at once", not a date in year 1.
    func testPromptZeroNotBefore() throws {
        let p = try decode(Prompt.self, """
        {"id":"p-1a2b3c4d","created_at":"2026-08-26T09:00:00Z","author":"owner","target":"t-1a2b3c4d",
         "not_before":"0001-01-01T00:00:00Z","text":"go on","state":"queued"}
        """)
        XCTAssertNil(p.not_before)
        XCTAssertEqual(p.whenLabel, "now")
        let later = try decode(Prompt.self, """
        {"id":"p-2","created_at":"2026-08-26T09:00:00Z","author":"owner","target":"new","not_before":"2026-08-27T09:00:00Z","text":"x","state":"queued"}
        """)
        XCTAssertNotNil(later.not_before)
        XCTAssertTrue(later.startsNewSession)
    }

    /// The "Coming up" clock: a wake in another year says the year, and the
    /// open strip draws five, then "N more".
    func testPromptWhenLabelAndComingUpWindow() throws {
        let cal = Calendar.current
        let now = cal.date(from: DateComponents(year: 2026, month: 10, day: 21, hour: 17, minute: 0))!
        func wake(_ y: Int, _ mo: Int, _ d: Int, _ h: Int, _ mi: Int) throws -> Prompt {
            let t = cal.date(from: DateComponents(year: y, month: mo, day: d, hour: h, minute: mi))!
            return try decode(Prompt.self, #"{"id":"p-3","created_at":"2026-10-21T00:00:00Z","author":"hub","target":"t-1","not_before":"\#(t.ISO8601Format())","text":"x","state":"queued"}"#)
        }
        XCTAssertEqual(try wake(2026, 10, 21, 17, 47).whenLabel(now: now), "in 47m")
        XCTAssertTrue(try wake(2026, 10, 22, 10, 0).whenLabel(now: now).hasPrefix("tomorrow "))
        XCTAssertFalse(try wake(2026, 11, 5, 9, 0).whenLabel(now: now).contains("2026"))
        XCTAssertTrue(try wake(2027, 11, 5, 10, 30).whenLabel(now: now).contains("2027"))
        XCTAssertEqual(comingUpShown(24, all: false), 5)
        XCTAssertEqual(comingUpShown(24, all: true), 24)
        XCTAssertEqual(comingUpShown(3, all: false), 3)
        XCTAssertEqual(comingUpMoreLabel(19), "19 more")
    }

    func testModelSettingMissingKeys() throws {
        let m = try decode(ModelSetting.self, #"{"default_model":"claude-opus-5"}"#)
        XCTAssertEqual(m.default_model, "claude-opus-5")
        XCTAssertFalse(m.explicit)
        XCTAssertEqual(m.options, [])
    }

    /// The "will run:" block: a string prints as itself, an object as JSON.
    func testActionExecPayload() throws {
        let base = #""id":"act-1","created_at":"2026-08-26T09:00:00Z","updated_at":"2026-08-26T09:00:00Z","project":"life","kind":"commit","title":"t","detail":"","gated":true,"exec_type":"shell","state":"proposed""#
        let s = try decode(Action.self, "{\(base),\"exec_payload\":\"git commit -m x\"}")
        XCTAssertEqual(s.exec_payload?.text, "git commit -m x")
        let o = try decode(Action.self, "{\(base),\"exec_payload\":{\"cmd\":\"make\",\"args\":[\"check\"],\"n\":2}}")
        XCTAssertEqual(o.exec_payload?.text.contains("\"cmd\" : \"make\""), true)
        XCTAssertEqual(o.exec_payload?.text.contains("\"n\" : 2"), true)
        let none = try decode(Action.self, "{\(base),\"exec_payload\":null}")
        XCTAssertNil(none.exec_payload)
    }
}
