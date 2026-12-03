import PhotosUI
import SwiftUI

/// One link's pane (shared/api.md "Doors and links"): the owner is a guest in
/// another hub's chat. That hub's open cards first (a close button only where
/// the card carries one), then the chat
/// as bubbles (his own words on his side, his pictures above them from this
/// device's copy), then the box with its picture button. Everything comes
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
    /// Pictures picked for the next message, made ready to send; `preparing`
    /// counts those still being read out of Photos and redrawn.
    @State private var picks: [LinkPictures.Pick] = []
    @State private var pickerItems: [PhotosPickerItem] = []
    @State private var preparing = 0
    /// His sent pictures kept on this device, by message.
    @State private var kept = LinkShot.posed ? LinkShot.kept : LinkPictures.Store()

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 8) {
                    if let error { ErrorBanner(message: error) }
                    if !cards.isEmpty {
                        VStack(alignment: .leading, spacing: 0) {
                            // By the card itself, so a hidden or closed one takes only its own row.
                            ForEach(Array(cards.enumerated()), id: \.element) { i, c in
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
            kept = LinkPictures.load(link.name)
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(for: .seconds(10))
            }
        }
    }

    /// A card as that hub words it: the title, its spoken line, its day, and
    /// one button when it carries `close` (Done, Read it); a decision has none.
    /// Any card with a handle can be hidden: off this view, still open there.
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
            if let key = c.key {
                Button("Hide") { close(key: key, verb: "hide") }
                    .buttonStyle(.bordered).controlSize(.small).tint(.secondary)
                    .disabled(closing.contains(key))
                    .accessibilityHint("Takes it off your view; it stays open for them")
            }
        }
        .padding(.horizontal, 12).padding(.vertical, 9)
    }

    /// Closed or hidden (204): the card goes at once, then the chat is read again. A 409
    /// (it changed or went) only reads again; anything else says the hub's
    /// error and keeps it up until the next poll.
    private func close(key: String, verb: String) {
        closing.insert(key)
        Task {
            defer { closing.remove(key) }
            do {
                if verb == "hide" {
                    try await hub.linkHide(link.name, key: key)
                } else {
                    try await hub.linkClose(link.name, key: key, verb: verb)
                }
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

    /// A message: his pictures (this device's copy) above his words. His
    /// picture with no words and no copy here (sent from elsewhere) says
    /// "Picture".
    private func bubble(_ m: LinkMessage) -> some View {
        let pics = m.mine ? kept.pictures(m.id).compactMap { UIImage(data: $0) } : []
        return HStack {
            if m.mine { Spacer(minLength: 48) }
            VStack(alignment: m.mine ? .trailing : .leading, spacing: 2) {
                if !pics.isEmpty {
                    HStack(spacing: 4) {
                        ForEach(Array(pics.enumerated()), id: \.offset) { _, img in
                            Image(uiImage: img).resizable().scaledToFill()
                                .frame(width: 112, height: 112)
                                .clipShape(RoundedRectangle(cornerRadius: 12))
                        }
                    }
                }
                if !m.text.isEmpty || pics.isEmpty {
                    Text(m.text.isEmpty && m.mine ? "Picture" : m.text).font(.body).textSelection(.enabled)
                        .padding(.horizontal, 12).padding(.vertical, 8)
                        .foregroundStyle(m.mine ? Color.white : Color.primary)
                        .opacity(m.text.isEmpty ? 0.7 : 1)
                        .background(m.mine ? Color.accentColor : Color(uiColor: .secondarySystemGroupedBackground),
                                    in: RoundedRectangle(cornerRadius: 16))
                }
                Text(dayClock(m.ts)).font(.caption2).foregroundStyle(.secondary).padding(.horizontal, 4)
            }
            if !m.mine { Spacer(minLength: 48) }
        }
    }

    private var canSend: Bool {
        let t = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        return !sending && preparing == 0 && (!t.isEmpty || !picks.isEmpty) && t.count <= 4000
    }

    private var composer: some View {
        VStack(alignment: .leading, spacing: 6) {
            if !picks.isEmpty || preparing > 0 { pickStrip }
            HStack(alignment: .bottom, spacing: 8) {
                PhotosPicker(selection: $pickerItems, maxSelectionCount: max(1, LinkPictures.most - picks.count),
                             matching: .images, photoLibrary: .shared()) {
                    Image(systemName: "photo").font(.system(size: 22)).frame(width: 30, height: 36)
                }
                .buttonStyle(.plain).foregroundStyle(Color.accentColor)
                .disabled(sending || picks.count + preparing >= LinkPictures.most)
                .accessibilityLabel("Picture")
                field
            }
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
        .background(.bar)
        .onChange(of: pickerItems) { _, items in
            guard !items.isEmpty else { return }
            pickerItems = []
            pick(Array(items.prefix(max(0, LinkPictures.most - picks.count - preparing))))
        }
    }

    /// The picked pictures over the box, each with its ×.
    private var pickStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(picks) { p in
                    ZStack(alignment: .topTrailing) {
                        if let img = UIImage(data: p.thumb) {
                            Image(uiImage: img).resizable().scaledToFill()
                                .frame(width: 56, height: 56).clipShape(RoundedRectangle(cornerRadius: 8))
                        }
                        Button { picks.removeAll { $0.id == p.id } } label: {
                            Image(systemName: "xmark.circle.fill").symbolRenderingMode(.palette)
                                .foregroundStyle(.white, .black.opacity(0.6))
                                .padding(2)
                                // A 44 pt tap, the × where it was (#313).
                                .frame(width: 44, height: 44, alignment: .topTrailing)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Remove")
                    }
                }
                if preparing > 0 { ProgressView().frame(width: 56, height: 56) }
            }
        }
    }

    /// Each picked photo out of Photos (an iPhone's HEIC included) and
    /// redrawn as a JPEG off the main actor, in the order picked.
    private func pick(_ items: [PhotosPickerItem]) {
        guard !items.isEmpty else { return }
        preparing += items.count
        Task {
            for item in items {
                let data = try? await item.loadTransferable(type: Data.self)
                let p = await Task.detached { data.flatMap(LinkPictures.prepare) }.value
                preparing -= 1
                if let p { picks.append(p) } else { error = "That picture could not be made ready to send." }
            }
        }
    }

    private var field: some View {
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
            if kept.claim(messages) { LinkPictures.save(kept, link.name) }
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
        let sent = picks, last = messages.last?.id ?? 0
        Task {
            do {
                try await hub.linkSay(link.name, text: t, pictures: sent.map(\.jpeg))
                if !sent.isEmpty {
                    kept.sent(after: last, text: t, thumbs: sent.map(\.thumb))
                    LinkPictures.save(kept, link.name)
                    picks.removeAll { p in sent.contains { $0.id == p.id } }
                }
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

/// The owner's pictures through a link (shared/api.md, POST /links/{name}/say).
/// The door takes a JPEG, PNG, GIF or WebP of at most 3.75 MB, four a message,
/// and refuses an iPhone's HEIC, so each picked photo is redrawn as a JPEG
/// (AttachmentDraft.jpeg: 1600 px, about half a MB). The other hub's chat
/// brings his words back but never his pictures, so a small copy of each
/// sent one is kept on this device and filed under its message once the chat
/// has it: the first of his after the send with the same words.
enum LinkPictures {
    static let most = 4
    static let bytes = 15 << 18
    /// The messages whose copies are kept, newest first.
    static let keep = 40

    struct Pick: Identifiable, Sendable {
        let id = UUID()
        let jpeg: Data
        let thumb: Data
    }

    /// A photo's bytes, any kind UIImage reads, as a JPEG to send and a
    /// thumbnail; nil when it cannot be read or will not fit.
    static func prepare(_ data: Data) -> Pick? {
        guard let img = UIImage(data: data), let out = AttachmentDraft.jpeg(img), out.0.count <= bytes,
              let thumb = thumbnail(img) else { return nil }
        return Pick(jpeg: out.0, thumb: thumb)
    }

    /// 360 px on the long side, enough for a bubble's 112 pt at 3x.
    static func thumbnail(_ image: UIImage) -> Data? {
        let px = CGSize(width: image.size.width * image.scale, height: image.size.height * image.scale)
        guard px.width > 0, px.height > 0 else { return nil }
        let k = min(1, 360 / max(px.width, px.height))
        let size = CGSize(width: (px.width * k).rounded(), height: (px.height * k).rounded())
        let fmt = UIGraphicsImageRendererFormat.preferred()
        fmt.scale = 1
        fmt.opaque = true
        return UIGraphicsImageRenderer(size: size, format: fmt).image { _ in image.draw(in: CGRect(origin: .zero, size: size)) }
            .jpegData(compressionQuality: 0.7)
    }

    struct Sent: Codable {
        var after: Int
        var text: String
        var thumbs: [Data]
    }

    struct Store: Codable {
        /// Sent, waiting for its message to come back in the chat.
        var waiting: [Sent] = []
        /// Thumbnails by message id.
        var by: [Int: [Data]] = [:]

        func pictures(_ id: Int) -> [Data] { by[id] ?? [] }

        mutating func sent(after: Int, text: String, thumbs: [Data]) {
            waiting = Array((waiting + [Sent(after: after, text: text, thumbs: thumbs)]).suffix(8))
        }

        /// Files each waiting send under its message; true when one moved.
        mutating func claim(_ messages: [LinkMessage]) -> Bool {
            var left: [Sent] = []
            for s in waiting {
                if let m = messages.first(where: { $0.mine && $0.id > s.after && by[$0.id] == nil
                    && $0.text.trimmingCharacters(in: .whitespacesAndNewlines) == s.text }) {
                    by[m.id] = s.thumbs
                } else {
                    left.append(s)
                }
            }
            guard left.count != waiting.count else { return false }
            waiting = left
            for id in by.keys.sorted(by: >).dropFirst(LinkPictures.keep) { by[id] = nil }
            return true
        }
    }

    private static func file(_ name: String) -> URL? {
        guard let dir = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first?
            .appendingPathComponent("link-pictures", isDirectory: true) else { return nil }
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let safe = name.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? "link"
        return dir.appendingPathComponent(safe + ".json")
    }

    static func load(_ name: String) -> Store {
        guard let url = file(name), let d = try? Data(contentsOf: url),
              let s = try? JSONDecoder().decode(Store.self, from: d) else { return Store() }
        return s
    }

    static func save(_ s: Store, _ name: String) {
        guard let url = file(name), let d = try? JSONEncoder().encode(s) else { return }
        try? d.write(to: url, options: [.atomic, .completeFileProtection])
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
            LinkMessage(id: 4, ts: Date(timeIntervalSince1970: 1_795_000_900), from: "you", text: "This one?"),
        ],
        cards: [
            LinkCard(key: "k1", title: "Pick a venue", say: "Two are open on the 14th.", day: "2026-12-14"),
            LinkCard(key: "k2", title: "Send the guest count", close: "done"),
            LinkCard(key: "k3", title: "The menu is set", close: "read"),
        ])
    /// His picture on message 4: a drawn stand-in, no photo.
    static var kept: LinkPictures.Store {
        let fmt = UIGraphicsImageRendererFormat.preferred()
        fmt.scale = 1
        let img = UIGraphicsImageRenderer(size: CGSize(width: 360, height: 270), format: fmt).image { c in
            UIColor.systemTeal.setFill(); c.fill(CGRect(x: 0, y: 0, width: 360, height: 270))
            UIColor.systemYellow.setFill(); c.cgContext.fillEllipse(in: CGRect(x: 230, y: 30, width: 80, height: 80))
            UIColor.systemGreen.setFill(); c.fill(CGRect(x: 0, y: 190, width: 360, height: 80))
        }
        var s = LinkPictures.Store()
        if let d = img.jpegData(compressionQuality: 0.7) { s.by[4] = [d] }
        return s
    }
}
