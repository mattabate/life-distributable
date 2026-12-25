// Ask cards: one ask drawn inside its own session (the one shared `Card`,
// Card.swift). On the Sessions list a card is a cell on its session's row
// (`MiniCard`, ThreadRows.swift), the console's `.ask.mini`.
//
// A `surface=web` ask is a cell like any other: the phone's layout mirrors
// the web UI.
//
// The inline face draws nothing of its own. It decides
// the WORDS on the row (the console's askHTML, one list): Restart · Dismiss
// on a crash, Install alone on a build, Respond · Read on a read, and on
// everything else the hub's outcomes (Decided · Reply)
// then Dismiss. Each outcome arms the chat bar with that pick.
import SwiftUI

/// One ask on the board: what the agent needs, from which session, how long
/// ago. Tap → the session scrolled to the reply that raised it. Swipe →
/// Done (agent is told and carries on) or Dismiss (just recorded).
struct OpenAsk: Identifiable, Hashable {
    let thread: Thread
    let message: Int?
    /// The card to land on in the chat: a tapped approval, or the board's
    /// `first` for a session row.
    var card: String? = nil
    /// The chat bar comes up replying to this card (a calendar row's Respond).
    var arm: ArmedReply? = nil
    var id: String { thread.id }
}

/// How a card's button reaches the chat bar of the session it sits in (the
/// bar then shows a "replying to this" banner): the ask and the
/// outcome value picked ("" for words alone). ThreadDetail sets it; anywhere
/// else the button opens the Respond sheet on that pick instead.
@MainActor final class AskReplyHook {
    let arm: (Ask, String) -> Void
    /// One step of an item's card, staged on the bar.
    let step: (Ask, CalStep, String) -> Void
    init(_ arm: @escaping (Ask, String) -> Void, step: @escaping (Ask, CalStep, String) -> Void) { self.arm = arm; self.step = step }
}

private struct AskReplyHookKey: EnvironmentKey { static let defaultValue: AskReplyHook? = nil }

extension EnvironmentValues {
    var askReply: AskReplyHook? {
        get { self[AskReplyHookKey.self] }
        set { self[AskReplyHookKey.self] = newValue }
    }
}

/// One ask inside its own session, right under the reply that raised it: full
/// detail (no truncation — this is the place to read it) and the one button
/// row. A closed ask stays as its row so the thread still reads sensibly
/// afterwards.
struct AskCard: View {
    @Environment(HubClient.self) private var hub
    @Environment(BoardStore.self) private var store
    @Environment(\.askReply) private var askReply
    @Environment(\.armedPicks) private var armedPicks
    let a: Ask
    var goals: [Goal] = []
    /// The dollars of the turn that raised it, on its first card (ThreadDetail).
    var cost: Double = 0
    var reload: () async -> Void = {}
    @State private var error: String?
    @State private var busy = false
    /// The Respond sheet, opened on this outcome (nil = not open) — outside a
    /// session, where there is no chat bar to arm.
    @State private var responding: Pick?
    private struct Pick: Identifiable { let outcome: String; var id: String { outcome } }

    /// The hub's one word for what the card wants (store.AskVerb) — the
    /// console's words ("grant"/"restart"/"for you").
    var kindLabel: String { a.verb ?? "for you" }
    var kindIcon: String {
        switch a.kind { case "decision": "questionmark"; case "access": "key"; case "physical": "hand.raised"; case "read": "text.alignleft"; case "install": "square.and.arrow.down"; case "error": "exclamationmark.triangle"; default: "exclamationmark" }
    }
    /// Anything that is not still the owner's to act on — the hub's `closed`
    /// (store.AskStanding). "superseded" is closed: an old install card must
    /// not keep an Install button once a newer build is on the phone. Only
    /// open and answered cards draw buttons.
    var closed: Bool { a.isClosed }
    /// What "Copy link" copies: the ask's own link.
    var shareURL: URL? { a.firstLink }
    /// Needs action → red; something to read → blue (a read is the owner's
    /// next action but not a stopped session, so it can never wear red). An
    /// app update → teal, its own kind of cell. Inside a session a replied ask stays red until the
    /// agent closes it; a closed one is grey.
    ///
    /// A session-limit pause (the hub's `resumes_at`) is amber: nothing broke
    /// and nothing is the owner's to do — it comes back on its own.
    var tint: Color {
        paused ? .orange : a.kind == "error" ? .secondary : a.kind == "read" ? .accentColor : a.kind == "install" ? .teal : .red
    }
    /// A crash that is only the plan's session limit: the hub resumes it at
    /// `resumes_at`, and Restart is "Resume now".
    var paused: Bool { a.kind == "error" && a.resumes_at != nil }

    var body: some View {
        Card(tint: tint,
             mark: paused ? "pause.circle" : a.kind == "read" || a.kind == "install" ? kindIcon : "hand.raised.fill",
             caption: a.state == "answered" ? "waiting on agent" : kindLabel,
             right: a.goal_id.map { g in goals.first { $0.id == g }?.title ?? g } ?? "",
             cost: cost,
             title: a.title,
             text: a.detailWithoutLinks,
             said: a.said ?? "",
             unfolded: !Card.folds(kind: a.kind, said: a.said ?? "", title: a.title, thread: a.thread_title ?? ""),
             key: "ask:" + a.id,
             thread: a.thread_id,
             waiting: !closed && a.waiting_to_speak == true && !store.hushed.contains(a.id),
             speaking: !closed && a.speaking == true && !store.hushed.contains(a.id),
             hush: { Task { await cardAct(busy: $busy, error: $error, reload: {}) { try await store.hush(cards: [a.id], thread: a.thread_id, hub: hub, reload: reload) } } },
             // A calendar item's steps: each its own Did it · Skip · Reply, on
             // the one card, staged on the chat's bar until Send.
             extra: paused && !closed ? AnyView(PauseBar(from: a.created_at, to: a.resumes_at!))
                : (a.steps ?? []).isEmpty ? nil : AnyView(CalStepsList(calID: a.cal_id, steps: a.steps ?? [], stage: stepStage)),
             extraShown: true,
             line: a.resolution.flatMap { $0.isEmpty ? nil : $0 } ?? (a.state == "superseded" ? "replaced by a newer card" : ""),
             // Closed (done, dismissed, a read marked Read), it is its row,
             // Reopen inside (the console's askHTML `folded`).
             folded: !closed ? nil : a.folded == "dismissed" || a.state == "dismissed" ? "✕ dismissed" : "✓ " + (a.folded ?? a.state),
             buttons: buttons, busy: busy, error: error)
        // The owner's tick boxes on an open card, kept on the hub so the
        // session sees where they are; ticking them all closes nothing. None
        // where the link lines were taken out: the hub counts boxes on those too.
        .environment(\.tickHook, closed || a.detailWithoutLinks != a.detail ? nil : TickHook { [hub, id = a.id] (n: Int, on: Bool) in try await hub.tickAsk(id, n: n, on: on) })
        .environment(\.tickForm, a.kind == "decision")
        .contextMenu {
            if !closed { Button { respond("") } label: { Label("Respond", systemImage: "arrowshape.turn.up.left") } }
            if !closed, a.kind == "read" {
                Button { Task { await resolve("done", note: a.readWord) } } label: { Label("Read", systemImage: "checkmark") }
            } else if !closed, a.kind != "install" || (!a.isMacInstall && a.phoneLink == nil) {
                Button { dismiss.act() } label: { Label("Dismiss", systemImage: "xmark") }
            }
            Button { copyPlain(copyText(a.said ?? "", a.detailWithoutLinks)) } label: { Label("Copy text", systemImage: "doc.on.doc") }
            if let u = shareURL {
                Button { UIPasteboard.general.url = u } label: { Label("Copy link", systemImage: "link") }
            }
        }
        // Answered = unsaid, the owner's own Play of it included: the replay
        // used to run on after the card was closed.
        .onChange(of: closed) { _, now in
            let line = (a.said ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if now, !line.isEmpty, Speaker.shared.saying == line { Speaker.shared.stop() }
        }
        .sheet(item: $responding) { RespondSheet(subject: RespondSubject(ask: a, first: $0.outcome), reload: reload) }
    }

    /// The row's words — the console's askHTML list, one card at a time.
    private func fold(back: Bool) -> CardButton {
        foldButton(.ask, a.id, back: back, hub: hub, busy: $busy, error: $error, reload: reload)
    }
    private var dismiss: CardButton { fold(back: false) }

    private var buttons: [CardButton] {
        if closed {
            // Open link stays on a folded card: the URL was the point of it.
            // Every closed card but an install reopens — the hub's `reopen`
            // (the owner 2026-09-29: "every kind of cell should be reopenable
            // except for the install cells").
            let link = a.isFolded ? a.firstLink.map { u in [CardButton(label: "Open link", url: u)] } ?? [] : []
            return link + (a.reopen == true ? [fold(back: true)] : [])
        }
        switch a.kind {
        case "error" where paused:
            return [CardButton(label: busy ? "Resuming…" : "Resume now", primary: true) { Task { await restart() } }, dismiss]
        case "error":
            // The error text is the whole story; the one thing worth doing to
            // a dead run is running it again.
            return [CardButton(label: busy ? "Restarting…" : "Restart", primary: true) { Task { await restart() } }, dismiss]
        case "install" where a.isMacInstall:
            // The desktop app's build (2026-09-30: "an install cell with the
            // word install, and myself clicking it should do the thing where
            // it kind of builds… in the background and then restart"). The
            // click runs the hub's `mac` lane (ops/mac-apply.sh): a staged
            // build restarts the Mac app in seconds, an unstaged one builds
            // first; the hub closes the card on the click, by "app", and
            // reopens it if the Mac still reports an older build 10 min
            // later. Works from the phone too — the hub does the work.
            // Install alone, no Dismiss beside it (one tap from dismissing a
            // build by accident); the next build's card replaces it.
            return [CardButton(label: busy ? "Installing…" : "Install", primary: true) {
                Task { await macInstall() }
            }]
        case "install" where a.phoneLink != nil:
            // The install cell is title + description + the one Install button.
            // Tapping it also closes the ask on the spot (by "app", no thread
            // relay): the board is a to-do list, so a tapped card must leave. The hub reopens
            // it if the phone still reports an older build 10 min later.
            let u = a.phoneLink!
            return [CardButton(label: u.scheme == "itms-services" ? "Install" : "Open link", primary: true, url: u) {
                guard u.scheme == "itms-services" else { return }
                // InstallState takes it from here: once the iOS prompt is
                // answered the app quits itself so the next icon tap is the
                // new build, with no manual restart.
                AppDelegate.push.install.tapped(a.title)
                Task { await resolve("done", by: "app", note: "tapped Install") }
            }]
        case "read":
            // Respond ARMS THE REPLY; Read is the silent close — done,
            // "Read it", the session never wakes — and folds the card.
            // Filled once it is on the bar, outlined until then (Card.swift).
            let onBar = armedPicks["ask:" + a.id] != nil
            return [CardButton(label: "Respond", primary: onBar, suggested: !onBar) { respond(a.outcomes?.first?.value ?? "done") },
                    CardButton(label: "Read") { Task { await resolve("done", note: a.readWord) } }]
        // An item with steps is answered a step at a time: no buttons for the
        // whole card, it closes when the last step is done or skipped.
        case _ where !(a.steps ?? []).isEmpty:
            return []
        default:
            // The hub's words (Decided · Reply), each
            // arming the bar with that pick, then Dismiss — the silent close.
            let os = a.outcomes ?? [], armed = armedPicks["ask:" + a.id]
            let picks = os.isEmpty ? [CardButton(label: "Respond", primary: armed != nil, suggested: armed == nil) { respond("") }]
                : outcomeButtons(os, armed: armed) { respond($0) }
            return picks + [dismiss]
        }
    }

    // MARK: - Acts

    /// A pick: inside a session it arms that session's chat bar with it;
    /// anywhere else it opens the sheet on that chip.
    func respond(_ outcome: String) {
        if let h = askReply { h.arm(a, outcome) } else { responding = Pick(outcome: outcome) }
    }

    /// Inside a session, its steps stage on the bar; elsewhere nil, and the
    /// rows close at once as on the calendar.
    var stepStage: StepStage? {
        guard let h = askReply else { return nil }
        let a = a, item = a.cal_id ?? a.id
        var armed: [Int: String] = [:]
        for s in a.steps ?? [] { armed[s.n] = armedPicks["step:\(item).\(s.n)"] }
        return StepStage(armed: armed, arm: { h.step(a, $0, $1) })
    }

    /// The Mac install card's click: the hub's `mac` lane. On the Mac itself,
    /// a build that is already staged is applied here and now (the
    /// unsent-words check, a clean quit); the hub's flag would
    /// reach the same end five seconds later.
    func macInstall() async {
        await cardAct(busy: $busy, error: $error, reload: reload) {
            let r = try await hub.appInstall(lane: "mac", ask: a.id, build: a.buildNumber)
            #if targetEnvironment(macCatalyst)
            if r.staged == true { MacUpdate.shared.applyFromCard() }
            else { MacUpdate.shared.building = a.buildNumber }
            #else
            _ = r
            #endif
        }
    }

    func resolve(_ state: String, by: String = "owner", note: String = "") async {
        await cardAct(busy: $busy, error: $error, reload: reload) { _ = try await hub.resolveAsk(a.id, state: state, note: note, by: by) }
    }

    /// Replay the turn this session died on; the card closes itself.
    func restart() async {
        await cardAct(busy: $busy, error: $error, reload: reload) { try await hub.retryAsk(a.id) }
    }
}

/// How far a paused session is through its wait: a thin amber bar from when
/// it paused to when the hub resumes it, then the two times and what is left.
struct PauseBar: View {
    let from: Date
    let to: Date

    var body: some View {
        TimelineView(.periodic(from: .now, by: 30)) { tl in
            let total = max(to.timeIntervalSince(from), 1)
            let done = min(max(tl.date.timeIntervalSince(from) / total, 0), 1)
            let left = Int((to.timeIntervalSince(tl.date) / 60).rounded(.up))
            VStack(spacing: 4) {
                GeometryReader { g in
                    ZStack(alignment: .leading) {
                        Capsule().fill(Color.secondary.opacity(0.2))
                        Capsule().fill(Color.orange).frame(width: g.size.width * done)
                    }
                }.frame(height: 4)
                HStack {
                    Text(from, format: .dateTime.hour().minute())
                    Spacer()
                    Text(left > 0 ? "\(to.formatted(.dateTime.hour().minute())) · \(left) min" : "resuming…")
                }.font(.caption2).foregroundStyle(.secondary)
            }
        }
    }
}
