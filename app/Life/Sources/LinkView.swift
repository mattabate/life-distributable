import SwiftUI

/// One link's pane (shared/api.md "Doors and links"): the owner is a guest in
/// another hub's chat. That hub's open cards first (a close button only where
/// the card carries one), then the chat
/// as bubbles (his own words on his side), then the box. Everything comes
/// through this hub's `/links/{name}` routes; the other hub decides what its
/// door shows, so nothing here is derived.
struct LinkView: View {
    @Environment(HubClient.self) private var hub
    let link: HubLink
    @State private var messages: [LinkMessage] = LinkShot.posed ? LinkShot.chat.messages : []
    @State private var cards: [LinkCard] = LinkShot.posed ? LinkShot.chat.cards ?? [] : []
    @State private var error: String?
    @State private var draft = ""
    @State private var focused = false
    @State private var sending = false
    /// The cards a close is in flight for, by key: their button waits.
    @State private var closing: Set<String> = []
    /// Reads started; one started before the last close (below `fresh`) is
    /// dropped, so a slow poll cannot bring a closed card back.
    @State private var reads = 0
    @State private var fresh = 0

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 8) {
                    if let error { ErrorBanner(message: error) }
                    if !cards.isEmpty {
                        VStack(alignment: .leading, spacing: 0) {
                            ForEach(Array(cards.enumerated()), id: \.offset) { i, c in
                                if i > 0 { Divider() }
                                cardRow(c)
                            }
                        }
                        .background(.background, in: RoundedRectangle(cornerRadius: 12))
                        .overlay { RoundedRectangle(cornerRadius: 12).strokeBorder(Color.primary.opacity(0.1), lineWidth: 1) }
                        .padding(.bottom, 6)
                    }
                    ForEach(messages) { m in bubble(m).id(m.id) }
                }
                .padding(.horizontal, 14).padding(.vertical, 10)
            }
            .background(Color(uiColor: .systemGroupedBackground))
            .onChange(of: messages.last?.id) { _, id in if let id { withAnimation { proxy.scrollTo(id, anchor: .bottom) } } }
        }
        .safeAreaInset(edge: .bottom) { composer }
        .navigationTitle(link.title)
        .navigationBarTitleDisplayMode(.inline)
        .askButton()
        // Every 10 s while the pane is up; leaving it cancels the loop.
        .task(id: link.name) {
            guard !LinkShot.posed else { return }
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(for: .seconds(10))
            }
        }
    }

    /// A card as that hub words it: the title, its spoken line, its day, and
    /// one button when it carries `close` (Done, Read it); a decision has none.
    private func cardRow(_ c: LinkCard) -> some View {
        HStack(alignment: .center, spacing: 10) {
            VStack(alignment: .leading, spacing: 2) {
                Text(c.title).font(.subheadline.weight(.semibold))
                if let s = c.say, !s.isEmpty { Text(s).font(.subheadline).foregroundStyle(.secondary) }
                if let d = c.day, !d.isEmpty { Text(d).font(.caption).foregroundStyle(.secondary) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            if let label = c.closeLabel, let key = c.key, let verb = c.close {
                Button(label) { close(key: key, verb: verb) }
                    .buttonStyle(.bordered).controlSize(.small)
                    .disabled(closing.contains(key))
            }
        }
        .padding(.horizontal, 12).padding(.vertical, 9)
    }

    /// Closed (204): the card goes at once, then the chat is read again. A 409
    /// (it changed or went) only reads again; anything else says the hub's
    /// error and keeps it up until the next poll.
    private func close(key: String, verb: String) {
        closing.insert(key)
        Task {
            defer { closing.remove(key) }
            do {
                try await hub.linkClose(link.name, key: key, verb: verb)
                cards.removeAll { $0.key == key }
                fresh = reads + 1
            } catch let e as APIError where e.status == 409 {
            } catch {
                // Kept on screen: a read now would clear it.
                self.error = error.localizedDescription
                return
            }
            await load()
        }
    }

    private func bubble(_ m: LinkMessage) -> some View {
        HStack {
            if m.mine { Spacer(minLength: 48) }
            VStack(alignment: m.mine ? .trailing : .leading, spacing: 2) {
                Text(m.text).font(.body).textSelection(.enabled)
                    .padding(.horizontal, 12).padding(.vertical, 8)
                    .foregroundStyle(m.mine ? Color.white : Color.primary)
                    .background(m.mine ? Color.accentColor : Color(uiColor: .secondarySystemGroupedBackground),
                                in: RoundedRectangle(cornerRadius: 16))
                Text(dayClock(m.ts)).font(.caption2).foregroundStyle(.secondary).padding(.horizontal, 4)
            }
            if !m.mine { Spacer(minLength: 48) }
        }
    }

    private var canSend: Bool {
        let t = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        return !sending && !t.isEmpty && t.count <= 4000
    }

    private var composer: some View {
        HStack(alignment: .bottom, spacing: 8) {
            ComposerField(text: $draft, placeholder: link.title, focused: $focused,
                          onReturn: Device.isMac ? { if canSend { send() } } : nil)
                .frame(maxWidth: .infinity, alignment: .leading)
                .frame(minHeight: 36)
                .padding(.horizontal, 10).padding(.vertical, 4)
                .background(Color(uiColor: .secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 18))
            Button { send() } label: {
                Image(systemName: "arrow.up.circle.fill").font(.system(size: 30))
            }
            .buttonStyle(.plain).foregroundStyle(canSend ? Color.accentColor : Color.secondary)
            .disabled(!canSend)
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
        .background(.bar)
    }

    /// The new messages after the last one held, and the cards whole.
    private func load() async {
        reads += 1
        let n = reads
        do {
            let c = try await hub.linkChat(link.name, after: messages.last?.id ?? 0)
            guard n >= fresh else { return }
            let held = Set(messages.map(\.id))
            messages += c.messages.filter { !held.contains($0.id) }
            cards = c.cards ?? []
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
    }

    private func send() {
        let t = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard canSend else { return }
        sending = true
        Task {
            do {
                try await hub.linkSay(link.name, text: t)
                draft = ""
                error = nil
                await load()
            } catch {
                self.error = error.localizedDescription
            }
            sending = false
        }
    }
}

/// LIFE_SHOT_LINK=1 (ops/screens.sh link): a posed link row on Sessions;
/// `open` (link-open) also opens it on a posed chat. Nothing is fetched or sent.
enum LinkShot {
    static let mode = ProcessInfo.processInfo.environment["LIFE_SHOT_LINK"] ?? ""
    static let posed = mode == "1" || mode == "open"
    static let opened = mode == "open"
    static let link = HubLink(name: "planner", title: "Planner")
    static let chat = LinkChat(
        messages: [
            LinkMessage(id: 1, ts: Date(timeIntervalSince1970: 1_795_000_000), from: "them", text: "Two places can do the 14th. Want the list?"),
            LinkMessage(id: 2, ts: Date(timeIntervalSince1970: 1_795_000_300), from: "you", text: "Yes please, and which one is closer."),
            LinkMessage(id: 3, ts: Date(timeIntervalSince1970: 1_795_000_600), from: "them", text: "The call is at 2."),
        ],
        cards: [
            LinkCard(key: "k1", title: "Pick a venue", say: "Two are open on the 14th.", day: "2026-12-14"),
            LinkCard(key: "k2", title: "Send the guest count", close: "done"),
            LinkCard(key: "k3", title: "The menu is set", close: "read"),
        ])
}
