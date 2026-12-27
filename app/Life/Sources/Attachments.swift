import SwiftUI
import PhotosUI
import Photos
import UIKit
import ImageIO
import UniformTypeIdentifiers
import QuickLook
import AVFoundation
import AVKit
import WebKit
import PDFKit

/// A document (a PDF, a CSV, an export) attached to a message, as opposed to
/// a picture: the bytes go up untouched under their own name, so the hub
/// keeps the extension and the session Reads the file page by page instead
/// of looking at it. Comes from the Files picker in the
/// composer or from the share sheet of any app (LifeShare → SharedInbox).
struct AttachedFile: Identifiable, Sendable {
    let id = UUID()
    let name: String
    let data: Data
    /// A file over `AttachmentDraft.maxFile`: its size, and no bytes read.
    var over = 0
    var isPDF: Bool { name.lowercased().hasSuffix(".pdf") }
}

/// Photos and files attached to a session message (new-session sheet or the
/// in-thread composer). Each is uploaded as an `app/photo` (or `app/upload`)
/// observation first; the returned blob refs ride along with the message
/// (shared/api.md "Threads").
@Observable @MainActor
final class AttachmentDraft {
    var images: [UIImage] = []
    /// Parallel to `images`: PHAsset local identifier when the image came from
    /// the Photos library (nil for camera shots and in-app snapshots). Used to
    /// offer deleting screenshots from the library after they are sent.
    var assetIDs: [String?] = []
    /// Documents, after the pictures (their refs follow the pictures' too).
    var files: [AttachedFile] = []
    var uploading = false
    /// Pictures and files still on their way into the box: library picks
    /// being read out of Photos, dropped files being copied. Each is a grey
    /// tile in the strip, and a send WAITS for them: a Send while the last
    /// pick was still loading used to go without it and leave it in the
    /// emptied box.
    var loading = 0
    /// Files turned away as too big, named under the strip until the next
    /// send: a dropped one used to vanish without a word.
    var refused: [AttachedFile] = []

    /// The most one file may be: the hub's upload cap (obs.go postObs). It
    /// was 16 MB here, under a minute of screen recording.
    nonisolated static let maxFile = 64 << 20

    /// Nothing in the box and nothing on its way.
    var isEmpty: Bool { images.isEmpty && files.isEmpty && loading == 0 }
    var count: Int { images.count + files.count + loading }

    /// Returns once everything on its way has landed (or failed).
    func settle() async {
        while loading > 0 { try? await Task.sleep(for: .milliseconds(50)) }
    }

    /// What the File picker offers, and what the box takes dropped or pasted:
    /// any file. Words dropped or pasted stay words: `isFile` decides.
    nonisolated static let fileTypes: [UTType] = [.data]

    func add(_ image: UIImage, assetID: String? = nil) { images.append(image); assetIDs.append(assetID) }
    func add(_ file: AttachedFile) { files.append(file) }
    func remove(at i: Int) { images.remove(at: i); if i < assetIDs.count { assetIDs.remove(at: i) } }
    func removeFile(at i: Int) { files.remove(at: i) }

    /// A picked file from the Files app (security-scoped URL): an image is a
    /// picture like any other, anything else rides as a document. Up to
    /// `maxFile`.
    func add(fileAt url: URL) {
        let scoped = url.startAccessingSecurityScopedResource()
        defer { if scoped { url.stopAccessingSecurityScopedResource() } }
        if let f = Self.read(url, named: nil) { add(f, picturesAsImages: true) }
    }

    /// A file's bytes and name, or its size alone when it is over `maxFile`
    /// (never read whole: a long recording is gigabytes).
    nonisolated static func read(_ url: URL, named: String?) -> AttachedFile? {
        // The Files app names a dragged file without its extension; the
        // copy it hands over keeps it.
        var name = named ?? url.lastPathComponent
        if (name as NSString).pathExtension.isEmpty, !url.pathExtension.isEmpty { name += "." + url.pathExtension }
        if let n = (try? url.resourceValues(forKeys: [.fileSizeKey]))?.fileSize, n > maxFile {
            return AttachedFile(name: name, data: Data(), over: n)
        }
        guard let data = try? Data(contentsOf: url), !data.isEmpty else { return nil }
        if data.count > maxFile { return AttachedFile(name: name, data: Data(), over: data.count) }
        return AttachedFile(name: name, data: data)
    }

    /// A file that arrived by name (picked, dropped on the box, pasted from
    /// Finder): a picture joins the pictures, anything else stays a document.
    func add(_ file: AttachedFile, picturesAsImages: Bool) {
        if file.over > 0 { refused.append(file); return }
        let ext = (file.name as NSString).pathExtension
        if picturesAsImages, let type = UTType(filenameExtension: ext), type.conforms(to: .image), let img = UIImage(data: file.data) {
            add(img)
        } else {
            add(file)
        }
    }

    /// Everything in the box, moved out of it: what a send uploads while the
    /// composer is already empty for the next message. Documents travel with
    /// the pictures — the session composer's send copied `images` alone, so a
    /// CSV whose chip the owner could see never left the Mac.
    func take() -> AttachmentDraft {
        let out = AttachmentDraft()
        out.images = images; out.assetIDs = assetIDs; out.files = files
        clear()
        return out
    }

    /// A failed send puts them back, unless something was attached since.
    func restore(_ taken: AttachmentDraft) {
        guard isEmpty else { return }
        images = taken.images; assetIDs = taken.assetIDs; files = taken.files
    }

    /// Everything dropped that is a file, into the box: a picture joins the
    /// pictures, anything else is a chip. True when there was a file to take.
    @discardableResult
    func take(dropped providers: [NSItemProvider]) -> Bool {
        let files = providers.filter(Self.isFile)
        loading += files.count
        for p in files {
            Self.loadFile(p) { [weak self] f in
                guard let self else { return }
                if let f { add(f, picturesAsImages: true) }
                loading -= 1
            }
        }
        return !files.isEmpty
    }

    /// Is this dropped or pasted item a FILE (a CSV out of Finder, a PDF from
    /// the Files app) rather than words? A text view takes any file whose
    /// type is text and types its contents into the draft — a 3 KB statement
    /// became the message itself. A file names itself: it
    /// is a file URL, or it carries a name and is not a run of copied text.
    nonisolated static func isFile(_ p: NSItemProvider) -> Bool {
        let types = p.registeredTypeIdentifiers
        if types.contains(UTType.fileURL.identifier) { return true }
        guard let name = p.suggestedName, !name.isEmpty else { return false }
        return !types.contains(UTType.utf8PlainText.identifier) && !types.contains(UTType.url.identifier)
    }

    /// The bytes and the name of a dropped or pasted file, same `maxFile`
    /// bound as a picked one. The load starts before this returns (a drop's
    /// providers are only good inside the drop); `done` runs on the main
    /// actor, with nil when there was nothing to read.
    nonisolated static func loadFile(_ p: NSItemProvider, done: @escaping @MainActor @Sendable (AttachedFile?) -> Void) {
        let finish: @Sendable (AttachedFile?) -> Void = { f in Task { @MainActor in done(f) } }
        let read: @Sendable (URL, String?) -> AttachedFile? = { url, named in
            let scoped = url.startAccessingSecurityScopedResource()
            defer { if scoped { url.stopAccessingSecurityScopedResource() } }
            return Self.read(url, named: named)
        }
        if p.registeredTypeIdentifiers.contains(UTType.fileURL.identifier) {
            // Finder on the Mac: the file itself, where it lives.
            _ = p.loadObject(ofClass: URL.self) { url, _ in finish(url.flatMap { read($0, nil) }) }
            return
        }
        guard let type = p.registeredTypeIdentifiers.first else { finish(nil); return }
        let named = p.suggestedName
        // The copy is deleted when this handler returns: read it inside.
        p.loadFileRepresentation(forTypeIdentifier: type) { url, _ in finish(url.flatMap { read($0, named) }) }
    }

    /// Downscale to ~1600px max side, JPEG 0.7 (~100–400 KB): enough for Claude
    /// to read a receipt or a meal, small enough for the tailnet. 1600 is not
    /// arbitrary — the model downsamples anything above ~1568px on its long
    /// edge, so every pixel past that is bytes the user waits for and nobody reads.
    ///
    /// Two things here are load-bearing:
    ///
    /// 1. `image.size` is in POINTS. An in-app snap comes back at scale 3, so
    ///    a 1320×2868-pixel screen measured 440×956 and the cap never bit.
    ///    Measure the PIXELS.
    /// 2. `UIGraphicsImageRenderer`'s default format takes the SCREEN's scale
    ///    — often 3 — so it would render `size` points at 3× and the JPEG
    ///    would come out at nine times the pixels asked for (a 5 MB photo
    ///    instead of ~450 KB: a long send, then a long download to draw a
    ///    220 pt bubble).
    ///
    /// `nonisolated` so the caller can do this off the main actor: it is a full
    /// decode, redraw and JPEG encode of a 12 MP photo, and on the main actor
    /// it froze the very spinner that is meant to say the send is alive.
    nonisolated static func jpeg(_ image: UIImage) -> (Data, CGSize)? {
        let maxSide: CGFloat = 1600
        let px = CGSize(width: image.size.width * image.scale, height: image.size.height * image.scale)
        guard px.width > 0, px.height > 0 else { return nil }
        let shrink = min(1, maxSide / max(px.width, px.height))
        let size = CGSize(width: (px.width * shrink).rounded(), height: (px.height * shrink).rounded())
        let fmt = UIGraphicsImageRendererFormat.preferred()
        fmt.scale = 1          // `size` is already in pixels — never re-apply the screen scale
        fmt.opaque = true      // JPEG has no alpha; an opaque context is cheaper
        let scaled = UIGraphicsImageRenderer(size: size, format: fmt).image { _ in image.draw(in: CGRect(origin: .zero, size: size)) }
        guard let d = scaled.jpegData(compressionQuality: 0.7) else { return nil }
        return (d, size)
    }

    /// Upload every image; returns blob refs in order. Throws on the first failure
    /// (nothing is sent to the session in that case, so the user can retry).
    ///
    /// Compress off the main actor, then upload the photos AT ONCE rather than
    /// one after another: away from home the hub is a relayed tailnet link
    /// where each serial round trip is a wait the user sits through with the
    /// spinner spinning.
    func upload(to hub: HubClient, threadID: String?) async throws -> [String] {
        uploading = true
        defer { uploading = false }
        // A pick still being read out of Photos joins the send, never the
        // next message's box.
        await settle()
        let imgs = images
        let docs = files
        let jobs: [(Data, CGSize)] = await Task.detached(priority: .userInitiated) {
            imgs.compactMap { Self.jpeg($0) }
        }.value
        return try await withThrowingTaskGroup(of: (Int, String).self) { group in
            for (i, job) in jobs.enumerated() {
                group.addTask { (i, try await hub.uploadSessionPhoto(job.0, threadID: threadID, size: job.1)) }
            }
            for (i, doc) in docs.enumerated() {
                group.addTask { (jobs.count + i, try await hub.uploadSessionFile(doc.data, name: doc.name, threadID: threadID)) }
            }
            var refs = [String](repeating: "", count: jobs.count + docs.count)
            for try await (i, ref) in group { refs[i] = ref }
            return refs
        }
    }

    func clear() { images = []; assetIDs = []; files = []; refused = [] }
}

/// A document tile, the same square as a picture's thumbnail beside it: a
/// PDF's first page (any other file its icon), the name along the bottom and
/// the ✕ in the corner. Drawn in the composer strip and as the first thing on
/// the new-session sheet.
struct FileChip: View {
    let file: AttachedFile
    var remove: (() -> Void)? = nil
    @State private var page: UIImage?
    var body: some View {
        ZStack {
            if let page {
                // The top of the page: its letterhead is what tells two apart.
                Image(uiImage: page).resizable().scaledToFill()
                    .frame(width: 72, height: 72, alignment: .top)
            } else {
                Color(.secondarySystemBackground)
                Image(systemName: file.isPDF ? "doc.richtext" : "doc").font(.title2).foregroundStyle(.secondary)
                    .padding(.bottom, 14)
            }
        }
        .frame(width: 72, height: 72)
        .overlay(alignment: .bottom) {
            Text(file.name).font(.system(size: 9, weight: .semibold)).lineLimit(1).truncationMode(.middle)
                .foregroundStyle(.white)
                .padding(.horizontal, 4).padding(.vertical, 2)
                .frame(maxWidth: .infinity)
                .background(.black.opacity(0.6))
        }
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay { RoundedRectangle(cornerRadius: 10).strokeBorder(Color(.separator), lineWidth: 0.5) }
        .overlay(alignment: .topTrailing) {
            if let remove {
                RemoveBadge(action: remove).accessibilityLabel("Remove \(file.name)")
            }
        }
        .help("\(file.name) · \(Fmt.bytes(file.data.count))")
        .task(id: file.id) {
            guard file.isPDF, page == nil else { return }
            page = PDFDocument(data: file.data)?.page(at: 0)?.thumbnail(of: CGSize(width: 216, height: 216), for: .cropBox)
        }
    }
}

/// Library hygiene: screenshots taken to feed sessions litter the camera
/// roll. After a message with library photos is sent, the
/// *screenshots* among them (PHAsset subtype, so meals/real photos never
/// trigger this) are offered for deletion. iOS itself shows the "Delete N
/// screenshots?" confirmation — Don't Allow is always one tap away and the
/// app never deletes anything without that system dialog.
enum PhotoCleanup {
    static func offerDeletingScreenshots(_ ids: [String?]) async {
        let ids = ids.compactMap { $0 }
        guard !ids.isEmpty else { return }
        let status = await PHPhotoLibrary.requestAuthorization(for: .readWrite)
        guard status == .authorized || status == .limited else { return }
        let fetched = PHAsset.fetchAssets(withLocalIdentifiers: ids, options: nil)
        var shots: [PHAsset] = []
        fetched.enumerateObjects { a, _, _ in if a.mediaSubtypes.contains(.photoScreenshot) { shots.append(a) } }
        guard !shots.isEmpty else { return }
        try? await PHPhotoLibrary.shared().performChanges { PHAssetChangeRequest.deleteAssets(shots as NSArray) }
    }
}

/// Camera + Library buttons and a thumbnail strip. Compact enough for a composer row.
struct AttachBar: View {
    @Bindable var draft: AttachmentDraft
    var compact = false
    @State private var pickerItems: [PhotosPickerItem] = []
    @State private var showCamera = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !draft.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(Array(draft.images.enumerated()), id: \.offset) { i, img in
                            Image(uiImage: img).resizable().scaledToFill()
                                .frame(width: 72, height: 72).clipShape(RoundedRectangle(cornerRadius: 10))
                                #if targetEnvironment(macCatalyst)
                                // A click on the chip opens the picture over
                                // the window, as a click on a sent picture
                                // does (BlobImage → MacLightbox); the ✕ above
                                // it keeps its own click.
                                .contentShape(RoundedRectangle(cornerRadius: 10))
                                .onTapGesture { MacLightbox.open(image: img, name: "picture \(i + 1).jpg") }
                                .help("Click to see it at full size")
                                #endif
                                .overlay(alignment: .topTrailing) {
                                    RemoveBadge { draft.remove(at: i) }.accessibilityLabel("Remove picture \(i + 1)")
                                }
                        }
                        ForEach(Array(draft.files.enumerated()), id: \.element.id) { i, f in
                            FileChip(file: f) { draft.removeFile(at: i) }
                        }
                        // One grey tile per picture still on its way in: four
                        // picked show as four, and Send waits for them.
                        ForEach(0..<draft.loading, id: \.self) { _ in
                            RoundedRectangle(cornerRadius: 10).fill(.quaternary)
                                .frame(width: 72, height: 72)
                                .overlay { ProgressView() }
                        }
                    }.padding(.vertical, 2)
                }
            }
            // A file too big to send says so where it was dropped, instead of
            // the drop doing nothing.
            ForEach(draft.refused) { f in
                HStack(spacing: 6) {
                    Image(systemName: "exclamationmark.triangle").foregroundStyle(.orange)
                    Text("\(f.name) is \(Fmt.bytes(f.over)); a file can be at most \(Fmt.bytes(AttachmentDraft.maxFile)).")
                        .lineLimit(2)
                    Button { draft.refused.removeAll { $0.id == f.id } } label: { Image(systemName: "xmark") }
                        .buttonStyle(.plain).accessibilityLabel("Dismiss")
                }
                .font(.footnote).foregroundStyle(.secondary)
            }
            if !compact {
                HStack {
                    Button { showCamera = true } label: { Label("Camera", systemImage: "camera") }
                        .disabled(!UIImagePickerController.isSourceTypeAvailable(.camera))
                    PhotosPicker(selection: $pickerItems, maxSelectionCount: 6, matching: .images, photoLibrary: .shared()) { Label("Library", systemImage: "photo.on.rectangle") }
                }.buttonStyle(.bordered)
            }
        }
        .fullScreenCover(isPresented: $showCamera) {
            CameraPicker(image: Binding(get: { nil }, set: { if let img = $0 { draft.add(img) } })).ignoresSafeArea()
        }
        .onChange(of: pickerItems) { _, items in
            guard !items.isEmpty else { return }
            Task { await draft.load(items); pickerItems = [] }
        }
    }

    /// Menu-style trigger for the composer: paperclip → Camera / Library / Paste.
    struct Menu: View {
        @Bindable var draft: AttachmentDraft
        @State private var pickerItems: [PhotosPickerItem] = []
        @State private var showCamera = false
        @State private var showLibrary = false
        @State private var showFiles = false
        #if targetEnvironment(macCatalyst)
        /// The desktop composer's bar draws this as the console's "Attach"
        /// button (a word in a hairline box) instead of the plus (the owner
        /// 2026-09-29: the desktop chat is the web chat).
        var label: String? = nil
        #endif
        var body: some View {
            SwiftUI.Menu {
                Button { showCamera = true } label: { Label("Take photo", systemImage: "camera") }
                    .disabled(!UIImagePickerController.isSourceTypeAvailable(.camera))
                Button { showLibrary = true } label: { Label("Photo library", systemImage: "photo.on.rectangle") }
                // The Files app: a PDF a bank app saved, a CSV export, a
                // screenshot the user filed — the session Reads it as a document.
                // The other road to the same place is the share sheet of the
                // app that has the file (LifeShare).
                Button { showFiles = true } label: { Label("File", systemImage: "doc") }
                // The clipboard road: the box itself takes ⌘V / long-press →
                // Paste, and here it is for a thumb with no keyboard. Only
                // offered when the clipboard holds a picture — `hasImages` is
                // a type check; `images` is read below, which is what makes
                // iOS ask "Allow Paste?", after the user chose it.
                if UIPasteboard.general.hasImages {
                    Button {
                        for img in UIPasteboard.general.images ?? [] { draft.add(img) }
                    } label: { Label("Paste picture", systemImage: "doc.on.clipboard") }
                }
            } label: {
                #if targetEnvironment(macCatalyst)
                if let label { WebSmallButton(text: label) } else {
                    Image(systemName: draft.isEmpty ? "plus.circle" : "plus.circle.fill").font(.system(size: 26))
                }
                #else
                Image(systemName: draft.isEmpty ? "plus.circle" : "plus.circle.fill").font(.system(size: 26))
                #endif
            }
            .accessibilityLabel("Attach photo")
            #if targetEnvironment(macCatalyst)
            // One plus, no chevron beside it (the owner 2026-09-29: "just a plus
            // button, not a plus button and a dropdown").
            .menuStyle(.button).buttonStyle(.plain).menuIndicator(.hidden).fixedSize()
            #endif
            .fullScreenCover(isPresented: $showCamera) {
                CameraPicker(image: Binding(get: { nil }, set: { if let img = $0 { draft.add(img) } })).ignoresSafeArea()
            }
            .photosPicker(isPresented: $showLibrary, selection: $pickerItems, maxSelectionCount: 6, matching: .images, photoLibrary: .shared())
            .fileImporter(isPresented: $showFiles, allowedContentTypes: AttachmentDraft.fileTypes, allowsMultipleSelection: true) { result in
                for url in (try? result.get()) ?? [] { draft.add(fileAt: url) }
            }
            .onChange(of: pickerItems) { _, items in
                guard !items.isEmpty else { return }
                Task { await draft.load(items); pickerItems = [] }
            }
        }
    }
}

extension AttachmentDraft {
    /// Load picked library items, remembering their asset ids (available because
    /// the pickers are bound to `.shared()`).
    ///
    /// All of them at once (Photos reads a 12 MP HEIC into JPEG bytes per
    /// pick, a second or more each, and one after another was seconds of
    /// Send-with-some-of-them), then into the box in the order picked.
    /// `loading` holds their tiles in the strip meanwhile.
    func load(_ items: [PhotosPickerItem]) async {
        loading += items.count
        defer { loading -= items.count }
        let loaded: [(Int, UIImage)] = await withTaskGroup(of: (Int, UIImage?).self) { group in
            for (i, item) in items.enumerated() {
                group.addTask { (i, (try? await item.loadTransferable(type: Data.self)).flatMap { UIImage(data: $0) }) }
            }
            var out: [(Int, UIImage)] = []
            for await (i, img) in group { if let img { out.append((i, img)) } }
            return out.sorted { $0.0 < $1.0 }
        }
        for (i, img) in loaded { add(img, assetID: items[i].itemIdentifier) }
    }
}

/// Renders a hub blob (authenticated fetch + in-memory cache). Blobs are immutable.
struct BlobImage: View {
    @Environment(HubClient.self) private var hub
    @Environment(\.pictureSet) private var pictureSet
    let ref: String
    var maxHeight: CGFloat = 220
    @State private var image: UIImage?
    @State private var failed = false
    @State private var full: URL?

    fileprivate static let cache = NSCache<NSString, UIImage>()

    var body: some View {
        Group {
            if let image {
                // A figure with no background of its own (an agent's SVG
                // chart) sits on white, never the card's tint.
                Image(uiImage: image).resizable().scaledToFit().background(Color.white)
            } else if failed {
                Label("photo unavailable", systemImage: "photo.badge.exclamationmark").font(.caption).foregroundStyle(.secondary).padding(8)
            } else {
                ProgressView().frame(width: 80, height: 80)
            }
        }
        .frame(maxHeight: maxHeight)
        .clipShape(RoundedRectangle(cornerRadius: 10))
        #if targetEnvironment(macCatalyst)
        // The console's click-to-enlarge (threads.js openImage): the whole
        // file over the whole window, Esc or a click closes (MacLightbox).
        .contentShape(Rectangle())
        .onTapGesture { if image != nil { MacLightbox.open(ref: ref, hub: hub, set: pictureSet) } }
        #else
        // The phone: the whole file in Quick Look, pinch to zoom - a picture
        // drawn as a small tile in a reply is opened to be read.
        .contentShape(Rectangle())
        .onTapGesture { if image != nil { Task { full = await blobTempFile(ref, hub: hub) } } }
        .quickLookPreview($full)
        #endif
        .task(id: ref) {
            if let c = Self.cache.object(forKey: ref as NSString) { image = c; return }
            #if targetEnvironment(macCatalyst)
            // On the Mac the cell draws up to `maxHeight` points tall on a 2×
            // screen, and a wide screenshot (2880×1800 at 180 pt = 288 pt
            // across) needs its WIDTH sharp: decode to the pixels it will
            // draw at, not `maxHeight × 3` on the longest side, which left a
            // wide picture at 540 px wide for a 576 px draw and a 220 pt cell
            // blurry (the owner 2026-09-30: "it's also low quality within the
            // context of the cells").
            let scale = max(2, UIScreen.main.scale)
            guard let d = try? await pictureBlob(ref, hub: hub),
                  let img = await Self.thumbnail(d, height: maxHeight, scale: scale) else { failed = true; return }
            Self.cache.setObject(img, forKey: ref as NSString)
            image = img
            MacLightbox.openIfShotAsks(ref: ref, hub: hub)
            #else
            guard let d = try? await pictureBlob(ref, hub: hub),
                  let img = await Self.thumbnail(d, max: Int(maxHeight * 3)) else { failed = true; return }
            Self.cache.setObject(img, forKey: ref as NSString)
            image = img
            #endif
        }
    }

    #if targetEnvironment(macCatalyst)
    /// The pixels a picture `pt` points tall needs on a `scale` screen: its
    /// height in pixels, or its width when it is wider than tall — the
    /// longest side is what `kCGImageSourceThumbnailMaxPixelSize` caps.
    /// Reads the file's own dimensions (and EXIF orientation, which swaps
    /// them) first; never decodes past the file's real size.
    nonisolated fileprivate static func thumbnail(_ data: Data, height pt: CGFloat, scale: CGFloat) async -> UIImage? {
        await Task.detached(priority: .userInitiated) {
            guard let src = CGImageSourceCreateWithData(data as CFData, nil) else { return nil }
            let props = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as? [CFString: Any]
            var w = CGFloat(props?[kCGImagePropertyPixelWidth] as? Int ?? 0)
            var h = CGFloat(props?[kCGImagePropertyPixelHeight] as? Int ?? 0)
            if let o = props?[kCGImagePropertyOrientation] as? UInt32, o >= 5 { swap(&w, &h) }
            let aspect = (w > 0 && h > 0) ? w / h : 1
            let need = Int((pt * scale * max(1, aspect)).rounded(.up))
            let opts: [CFString: Any] = [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceCreateThumbnailWithTransform: true,
                kCGImageSourceShouldCacheImmediately: true,
                kCGImageSourceThumbnailMaxPixelSize: min(max(need, 1), Int(max(w, h, 1))),
            ]
            guard let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
            return UIImage(cgImage: cg)
        }.value
    }
    #endif

    /// A phone photo arrives around 2200×4800. `UIImage(data:)` is cheap but
    /// lies: it decodes lazily, on whatever thread draws it — the main one,
    /// mid-scroll, at twenty times the pixels a 220 pt bubble can show. So
    /// decode once here, downsampled, off the main actor.
    nonisolated fileprivate static func thumbnail(_ data: Data, max px: Int) async -> UIImage? {
        await Task.detached(priority: .userInitiated) {
            let opts: [CFString: Any] = [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceCreateThumbnailWithTransform: true,   // honour the EXIF rotation
                kCGImageSourceShouldCacheImmediately: true,         // pay for the decode here, not at draw
                kCGImageSourceThumbnailMaxPixelSize: max(px, 1),
            ]
            guard let src = CGImageSourceCreateWithData(data as CFData, nil),
                  let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
            return UIImage(cgImage: cg)
        }.value
    }
}

/// Is this blob ref a picture? The hub stores a blob under its upload's own
/// extension, and the same list decides in the console (ui.js isImageRef).
/// SVG is a picture here too (a session's drawn diagram), though not to the
/// hub's threads.isImageBlob: uploads are never SVG.
func isImageRef(_ ref: String) -> Bool {
    let ext = (ref as NSString).pathExtension.lowercased()
    return ["png", "jpg", "jpeg", "gif", "webp", "heic", "heif", "avif", "svg"].contains(ext)
}

func isSVGRef(_ ref: String) -> Bool { (ref as NSString).pathExtension.lowercased() == "svg" }

/// A blob's bytes as something ImageIO decodes: the file itself, or for an
/// SVG a PNG drawn from it. ImageIO and UIImage cannot read SVG, and Quick
/// Look on the Mac app spins forever on one.
@MainActor
func pictureBlob(_ ref: String, hub: HubClient) async throws -> Data {
    let d = try await hub.blob(ref)
    guard isSVGRef(ref) else { return d }
    if let c = SVGRaster.cache.object(forKey: ref as NSString) { return c as Data }
    guard let png = await SVGRaster.png(d) else { throw APIError(error: "svg did not draw") }
    SVGRaster.cache.setObject(png as NSData, forKey: ref as NSString)
    return png
}

/// SVG → PNG through WebKit: the SVG drawn into a canvas in a page that is
/// never shown, so it needs no window. The long side is drawn at up to
/// `maxPixel`, a small drawing scaled up (at most 4×) so it stays sharp.
@MainActor
enum SVGRaster {
    static let cache = NSCache<NSString, NSData>()

    static func png(_ svg: Data, maxPixel: Int = 2400) async -> Data? {
        let web = WKWebView(frame: CGRect(x: 0, y: 0, width: 16, height: 16))
        // Width and height from the root's own attributes, else its viewBox
        // (an SVG with only a viewBox has no natural size of its own).
        let js = """
        const text = new TextDecoder().decode(Uint8Array.from(atob(b64), c => c.charCodeAt(0)));
        const root = new DOMParser().parseFromString(text, 'image/svg+xml').documentElement;
        const vb = (root.getAttribute('viewBox') || '').trim().split(/[\\s,]+/).map(Number);
        const num = a => { const v = parseFloat(root.getAttribute(a)); return /%/.test(root.getAttribute(a) || '') ? NaN : v; };
        let w = num('width'), h = num('height');
        if (!(w > 0) || !(h > 0)) { if (vb.length === 4 && vb[2] > 0 && vb[3] > 0) { w = vb[2]; h = vb[3]; } else { w = h = 1024; } }
        const img = new Image();
        img.src = 'data:image/svg+xml;base64,' + b64;
        await img.decode();
        const k = Math.min(maxPx / Math.max(w, h), 4);
        const c = document.createElement('canvas');
        c.width = Math.max(1, Math.round(w * k)); c.height = Math.max(1, Math.round(h * k));
        c.getContext('2d').drawImage(img, 0, 0, c.width, c.height);
        return c.toDataURL('image/png');
        """
        guard let r = try? await web.callAsyncJavaScript(js, arguments: ["b64": svg.base64EncodedString(), "maxPx": maxPixel], contentWorld: .page),
              let url = r as? String, let comma = url.firstIndex(of: ",") else { return nil }
        return Data(base64Encoded: String(url[url.index(after: comma)...]))
    }
}

/// A picture is drawn, an .html page is a file for a browser, anything else
/// (a PDF shared from another app) is a chip that opens in Quick Look — the
/// roads a chat attachment takes, decided by the ref alone.
struct BlobAttachment: View {
    let ref: String
    var maxHeight: CGFloat = 240
    var body: some View {
        if isImageRef(ref) { BlobImage(ref: ref, maxHeight: maxHeight) }
        else if isVideoRef(ref) { BlobVideo(ref: ref) }
        else if isHTMLRef(ref) { BlobHTML(ref: ref) }
        else { BlobDocument(ref: ref) }
    }
}

func isHTMLRef(_ ref: String) -> Bool {
    ["html", "htm"].contains((ref as NSString).pathExtension.lowercased())
}

/// An .html blob is a FILE, never a page inside the app (Quick Look opened it
/// as a viewer that could not be used). A thumbnail of the page's top, then
/// two buttons: **Download** — the Mac writes it to ~/Downloads under the
/// link's text ("report.html"), the phone offers the Files save sheet — and
/// **Open in browser** — the Mac hands the local copy to the default browser;
/// the phone sends Safari the hub's own URL (a local file cannot cross apps),
/// setting the cookie on the way (`/?code=…&next=`, a one-minute login code,
/// never the token). The console's twin is `attachHTML` in ui.js.
struct BlobHTML: View {
    @Environment(HubClient.self) private var hub
    let ref: String
    /// The link's [text] when it has one — the file's name on disk.
    var title: String = ""
    @State private var local: URL?
    @State private var failed = false
    @State private var saved = false
    @State private var exporting = false

    /// The file as it is kept: the link's text with the extension, else the
    /// blob's own name (its hash).
    var fileName: String {
        let t = title.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: "/", with: "-").replacingOccurrences(of: ":", with: "-")
        return t.isEmpty ? String(ref.split(separator: "/").last ?? "page.html") : t + ".html"
    }
    static let tile = FileStrip.tile
    /// The page is laid out at this width and scaled into the tile.
    static let pageWidth: CGFloat = 900

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Group {
                if let local {
                    HTMLThumb(url: local)
                        .frame(width: Self.pageWidth, height: Self.pageWidth * Self.tile.height / Self.tile.width)
                        .scaleEffect(Self.tile.width / Self.pageWidth, anchor: .topLeading)
                } else if failed {
                    Image(systemName: "doc.badge.exclamationmark").font(.title2).foregroundStyle(.secondary)
                        .frame(width: Self.tile.width, height: Self.tile.height)
                } else {
                    ProgressView().frame(width: Self.tile.width, height: Self.tile.height)
                }
            }
            .frame(width: Self.tile.width, height: Self.tile.height, alignment: .topLeading)
            .clipped()
            .background(Color.white, in: RoundedRectangle(cornerRadius: 8))
            .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Color.primary.opacity(0.1)))
            .allowsHitTesting(false)
            .accessibilityLabel(fileName)
            HStack(spacing: 6) {
                Button(saved ? "Saved to Downloads" : "Download") { Task { await download() } }
                    .disabled(local == nil || saved)
                Button("Open in browser") { Task { await openInBrowser() } }
                    .disabled(local == nil && failed)
            }
            .font(.caption.weight(.semibold)).buttonStyle(.bordered)
        }
        .task(id: ref) {
            guard local == nil else { return }
            if let url = await namedCopy() { local = url } else { failed = true }
        }
        #if !targetEnvironment(macCatalyst)
        .fileExporter(isPresented: $exporting, item: local, contentTypes: [.html], defaultFilename: fileName) { r in
            if case .success = r { saved = true }
        }
        #endif
    }

    /// The blob under its own name in the temp dir, so the browser's tab and
    /// the saved file both read "report.html", not a hash.
    private func namedCopy() async -> URL? {
        guard let raw = await blobTempFile(ref, hub: hub) else { return nil }
        let dir = raw.deletingPathExtension()
        let url = dir.appendingPathComponent(fileName)
        if FileManager.default.fileExists(atPath: url.path) { return url }
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return (try? FileManager.default.copyItem(at: raw, to: url)) != nil ? url : nil
    }

    private func download() async {
        guard let local else { return }
        #if targetEnvironment(macCatalyst)
        guard let downloads = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first else { return }
        var dest = downloads.appendingPathComponent(fileName)
        var n = 2
        while FileManager.default.fileExists(atPath: dest.path) {
            dest = downloads.appendingPathComponent("\(dest.deletingPathExtension().lastPathComponent.replacingOccurrences(of: #" \d+$"#, with: "", options: .regularExpression)) \(n).html")
            n += 1
        }
        if (try? FileManager.default.copyItem(at: local, to: dest)) != nil { saved = true }
        #else
        exporting = true
        #endif
    }

    private func openInBrowser() async {
        #if targetEnvironment(macCatalyst)
        guard let local else { return }
        _ = await UIApplication.shared.open(local)
        #else
        await openBlobInSafari(ref, hub: hub)
        #endif
    }
}

/// The top of an HTML file, drawn by WebKit with scripts off and no touch or
/// scroll of its own: a picture of the page, not a page.
struct HTMLThumb: UIViewRepresentable {
    let url: URL
    func makeUIView(context: Context) -> WKWebView {
        let c = WKWebViewConfiguration()
        c.defaultWebpagePreferences.allowsContentJavaScript = false
        let w = WKWebView(frame: .zero, configuration: c)
        w.isUserInteractionEnabled = false
        w.scrollView.isScrollEnabled = false
        w.scrollView.showsVerticalScrollIndicator = false
        w.loadFileURL(url, allowingReadAccessTo: url.deletingLastPathComponent())
        return w
    }
    func updateUIView(_ w: WKWebView, context: Context) {
        if w.url != url { w.loadFileURL(url, allowingReadAccessTo: url.deletingLastPathComponent()) }
    }
}

/// A document attachment in a chat: the file's name and a tap that fetches
/// the blob once and shows it in Quick Look (PDF, CSV, text — whatever iOS
/// can preview).
struct BlobDocument: View {
    @Environment(HubClient.self) private var hub
    let ref: String
    /// The link's [text] when it has one ("Shipping slip PDF"): a blob's
    /// own name is its hash.
    var title: String = ""
    @State private var local: URL?
    @State private var fetching = false
    @State private var failed = false

    var name: String { title.isEmpty ? String(ref.split(separator: "/").last ?? "file") : title }

    var body: some View {
        Button {
            if let local { preview = local } else { Task { await fetch() } }
        } label: {
            HStack(spacing: 8) {
                if fetching { ProgressView().controlSize(.small) }
                else { Image(systemName: failed ? "doc.badge.exclamationmark" : "doc.richtext").font(.title3) }
                Text(name).font(.caption.weight(.semibold)).lineLimit(1).truncationMode(.middle)
                Image(systemName: "arrow.up.forward.square").font(.caption).foregroundStyle(.secondary)
            }
            .padding(.horizontal, 10).padding(.vertical, 8)
            .background(Color(.secondarySystemBackground), in: RoundedRectangle(cornerRadius: 10))
        }
        .buttonStyle(.plain)
        .quickLookPreview($preview)
        .accessibilityLabel("Open \(name)")
    }
    @State private var preview: URL?

    private func fetch() async {
        fetching = true; defer { fetching = false }
        guard let url = await blobTempFile(ref, hub: hub) else { failed = true; return }
        local = url; preview = url
    }
}

func isAudioRef(_ ref: String) -> Bool {
    ["m4a", "mp3", "wav", "aac", "caf"].contains(ref.split(separator: ".").last.map { $0.lowercased() } ?? "")
}

/// An audio blob as a player, play/pause in place. The web's twin is an
/// `<audio controls>` element.
struct BlobAudio: View {
    @Environment(HubClient.self) private var hub
    let ref: String
    @State private var player: AVAudioPlayer?
    @State private var playing = false
    @State private var fetching = false
    @State private var failed = false
    private let tick = Timer.publish(every: 0.25, on: .main, in: .common).autoconnect()

    var body: some View {
        Button {
            Task { await toggle() }
        } label: {
            HStack(spacing: 8) {
                if fetching { ProgressView().controlSize(.small) }
                else { Image(systemName: failed ? "speaker.slash" : playing ? "pause.circle.fill" : "play.circle.fill").font(.title2) }
                Text(failed ? "Can't play" : playing ? "Playing" : "Play").font(.caption.weight(.semibold))
            }
            .padding(.horizontal, 10).padding(.vertical, 6)
            .background(Color(.secondarySystemBackground), in: RoundedRectangle(cornerRadius: 10))
        }
        .buttonStyle(.plain)
        .onReceive(tick) { _ in if playing, player?.isPlaying != true { playing = false } }
        .onDisappear { player?.stop(); playing = false }
        .accessibilityLabel(playing ? "Pause" : "Play")
    }

    private func toggle() async {
        if let player {
            if player.isPlaying { player.pause(); playing = false } else { player.play(); playing = true }
            return
        }
        fetching = true; defer { fetching = false }
        guard let url = await blobTempFile(ref, hub: hub), let p = try? AVAudioPlayer(contentsOf: url) else { failed = true; return }
        player = p
        p.play(); playing = true
    }
}

/// The X on an attached picture or file. The whole corner takes the click,
/// not the glyph's own pixels: a click on the circle's edge used to fall
/// through to the picture under it.
struct RemoveBadge: View {
    static let side: CGFloat = 36
    let action: () -> Void
    var body: some View {
        Button(action: action) {
            Image(systemName: "xmark.circle.fill").font(.title2)
                .foregroundStyle(.white, .black.opacity(0.6))
                .frame(width: Self.side, height: Self.side)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}

func isVideoRef(_ ref: String) -> Bool {
    ["mp4", "mov", "m4v", "webm"].contains((ref as NSString).pathExtension.lowercased())
}

/// A video blob plays in place on the app's own player (VideoStage): a click
/// on the picture plays and pauses, the play bar stays up, the arrow keys
/// step half a second, and Full screen and Download sit in the picture's top
/// corners, before it is played too. As a document chip it fetched the whole
/// file under a short timeout and then went to Quick Look, so a click showed
/// nothing. The player streams the hub's URL with the token (the hub serves
/// ranges), so it starts at once. AVFoundation has no WebM: that one is
/// Download only. The console's twin is `attachHTML`'s `<video>` in ui.js.
struct BlobVideo: View {
    @Environment(HubClient.self) private var hub
    let ref: String
    /// The link's [text] when it has one: the file's name on disk.
    var title: String = ""
    @State private var model: VideoModel?
    @State private var aspect: CGFloat = 16.0 / 9
    @State private var poster: UIImage?
    @State private var started = false
    @State private var progress: Double?
    @State private var saved: URL?
    @State private var failed = false
    @State private var exporting = false
    @State private var job: URLSessionDownloadTask?
    @State private var full = false

    var ext: String { (ref as NSString).pathExtension.lowercased() }
    var playable: Bool { ext != "webm" }
    var fileName: String { blobFileName(ref, title: title) }
    #if targetEnvironment(macCatalyst)
    static let width: CGFloat = 560   // the console's .att-video
    static let savedLabel = "Saved to Downloads"
    #else
    static let width: CGFloat = 300   // inside a FlowRow, so a fixed width
    static let savedLabel = "Saved"   // to Photos, else through the Files sheet
    #endif

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if playable {
                VideoStage(model: model, poster: poster, started: $started) {
                    VideoNub(symbol: "arrow.up.left.and.arrow.down.right", label: "Full screen") {
                        if !started { started = true; model?.toggle() }
                        full = true
                    }
                    .disabled(model == nil)
                    Spacer()
                    VideoNub(symbol: failed ? "exclamationmark.arrow.circlepath" : saved != nil ? "checkmark" : "arrow.down.to.line",
                             text: progress.map { "\(Int($0 * 100))%" },
                             label: failed ? "Download failed, try again" : saved != nil ? Self.savedLabel : "Download") { download() }
                        .disabled(progress != nil || saved != nil)
                }
                .frame(width: Self.width, height: (Self.width / aspect).rounded())
                .clipped()
                .background(Color.black)
                .clipShape(RoundedRectangle(cornerRadius: 8))
                .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Color.primary.opacity(0.1)))
            } else {
                HStack(spacing: 8) {
                    Button(failed ? "Download failed, try again" : saved != nil ? Self.savedLabel
                           : progress.map { "Downloading \(Int($0 * 100))%" } ?? "Download") { download() }
                        .disabled(progress != nil || saved != nil)
                    if progress == nil, saved == nil {
                        Text(fileName).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    }
                }
                .font(.caption.weight(.semibold)).buttonStyle(.bordered)
            }
        }
        .task(id: ref) { await load() }
        // The cover takes the card off screen: the video plays on in it.
        .onDisappear { if !full { model?.player.pause() } }
        .fullScreenCover(isPresented: $full) {
            if let model { VideoFullScreen(model: model) { full = false } }
        }
        #if !targetEnvironment(macCatalyst)
        .fileExporter(isPresented: $exporting, item: saved, contentTypes: [.movie], defaultFilename: fileName) { _ in }
        #endif
    }

    private var url: URL? { URL(string: hub.baseURL + "/api/v1/blobs/" + ref) }

    private func load() async {
        guard playable, model == nil, let url else { return }
        let asset = AVURLAsset(url: url, options: ["AVURLAssetHTTPHeaderFieldsKey": ["Authorization": "Bearer \(hub.token)"]])
        model = VideoModel(player: AVPlayer(playerItem: AVPlayerItem(asset: asset)))
        if let track = try? await asset.loadTracks(withMediaType: .video).first,
           let (size, t) = try? await track.load(.naturalSize, .preferredTransform) {
            let s = size.applying(t)
            if abs(s.width) > 0, abs(s.height) > 0 { aspect = abs(s.width) / abs(s.height) }
        }
        let gen = AVAssetImageGenerator(asset: asset)
        gen.appliesPreferredTrackTransform = true
        gen.maximumSize = CGSize(width: Self.width * 2, height: Self.width * 2)
        // 4 s in, past a fade from blank that many videos open with.
        let dur = (try? await asset.load(.duration).seconds) ?? 0
        // The bar's length before the first play (the player's clock has not ticked yet).
        if dur.isFinite, dur > 0 { model?.duration = dur }
        let at = dur > 8 ? 4 : dur / 2
        if let frame = try? await gen.image(at: CMTime(seconds: at, preferredTimescale: 600)).image {
            poster = UIImage(cgImage: frame)
        }
    }

    /// The whole file, with its percent on the button: the Mac saves it to
    /// ~/Downloads under the link's text, the phone puts it in Photos (the
    /// Files sheet when Photos says no).
    private func download() {
        guard let url, job == nil else { return }
        var req = URLRequest(url: url, timeoutInterval: 600)
        req.setValue("Bearer \(hub.token)", forHTTPHeaderField: "Authorization")
        failed = false; progress = 0
        let name = fileName
        let task = URLSession.shared.downloadTask(with: req) { tmp, resp, _ in
            var dest: URL?
            if let tmp, (resp as? HTTPURLResponse)?.statusCode == 200, let dir = blobSaveDir() {
                let d = freeFileURL(in: dir, name: name)
                if (try? FileManager.default.moveItem(at: tmp, to: d)) != nil { dest = d }
            }
            Task { @MainActor in
                job = nil; progress = nil
                if let dest { saved = dest; Task { if !(await saveToPhotos(dest, video: true)) { exporting = true } } } else { failed = true }
            }
        }
        job = task
        task.resume()
        Task { @MainActor in
            while job === task {
                progress = task.progress.fractionCompleted
                try? await Task.sleep(for: .milliseconds(250))
            }
        }
    }
}

/// One video's player and where it stands, for the stage's bar: the time, the
/// length and whether it plays, kept by the player's own clock.
@MainActor @Observable
final class VideoModel {
    let player: AVPlayer
    var time: Double = 0
    var duration: Double = 0
    var playing = false
    /// An arrow key's hop: short enough to land on one wanted frame.
    static let step = 0.5

    init(player: AVPlayer) {
        self.player = player
        _ = player.addPeriodicTimeObserver(forInterval: CMTime(value: 1, timescale: 10), queue: .main) { [weak self] t in
            MainActor.assumeIsolated { self?.tick(t.seconds) }
        }
    }

    private func tick(_ t: Double) {
        if t.isFinite { time = t }
        if let d = player.currentItem?.duration.seconds, d.isFinite, d > 0 { duration = d }
        playing = player.timeControlStatus != .paused
    }

    /// Play or pause; play at the end starts over.
    func toggle() {
        if playing { player.pause(); playing = false; return }
        if duration > 0, time >= duration - 0.05 { seek(to: 0) }
        player.play(); playing = true
    }

    /// To the exact frame: the default tolerance snaps to a keyframe, which
    /// can be seconds away from a half-second hop.
    func seek(to s: Double) {
        time = max(0, duration > 0 ? min(s, duration) : s)
        player.seek(to: CMTime(seconds: time, preferredTimescale: 600), toleranceBefore: .zero, toleranceAfter: .zero)
    }

    func hop(_ d: Double) { seek(to: time + d) }
}

/// The player's picture, and the keys once it has been clicked: left and
/// right hop half a second, space plays and pauses.
struct VideoSurface: UIViewRepresentable {
    let model: VideoModel
    /// Goes up by one each time the stage is clicked: take the keys.
    var focus = 0

    func makeUIView(context: Context) -> VideoSurfaceView { VideoSurfaceView() }
    func updateUIView(_ v: VideoSurfaceView, context: Context) {
        v.model = model
        v.playerLayer.player = model.player
        // The keys are taken after this update, never inside it: with an
        // accessibility client attached (VoiceOver, a screen recorder) a
        // first-responder change makes SwiftUI read its graph, which
        // mid-update is a cycle that never ends and freezes the app.
        if v.focus != focus {
            v.focus = focus; v.wantsKeys = true
            DispatchQueue.main.async { [weak v] in _ = v?.becomeFirstResponder() }
        }
    }
}

final class VideoSurfaceView: UIView {
    override class var layerClass: AnyClass { AVPlayerLayer.self }
    var playerLayer: AVPlayerLayer { layer as! AVPlayerLayer }
    var model: VideoModel?
    var focus = 0
    var wantsKeys = false

    override var canBecomeFirstResponder: Bool { true }
    // The full-screen cover asks for the keys before it has a window.
    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil, wantsKeys { DispatchQueue.main.async { [weak self] in _ = self?.becomeFirstResponder() } }
    }
    override var keyCommands: [UIKeyCommand]? {
        [(UIKeyCommand.inputLeftArrow, #selector(back)), (UIKeyCommand.inputRightArrow, #selector(forward)), (" ", #selector(space))].map {
            let c = UIKeyCommand(input: $0.0, modifierFlags: [], action: $0.1)
            c.wantsPriorityOverSystemBehavior = true
            return c
        }
    }
    @objc private func back() { model?.hop(-VideoModel.step) }
    @objc private func forward() { model?.hop(VideoModel.step) }
    @objc private func space() { model?.toggle() }
}

/// A video with the app's own controls over it: a click anywhere on the
/// picture plays and pauses, `top` sits along its top edge (the card's Full
/// screen and Download, the cover's Done), and the bar along the bottom never
/// hides. A frame of the video and a play button stand in until it is
/// started: the player alone is a blank box until it plays.
struct VideoStage<Top: View>: View {
    let model: VideoModel?
    let poster: UIImage?
    @Binding var started: Bool
    /// The full-screen cover: the keys are its own from the start.
    var keysAtOnce = false
    @ViewBuilder var top: () -> Top
    @State private var focus = 0

    var body: some View {
        ZStack {
            if let model {
                VideoSurface(model: model, focus: focus + (keysAtOnce ? 1 : 0))
                    .contentShape(Rectangle())
                    .onTapGesture { touched(); model.toggle() }
            }
            if !started {
                Group {
                    if let poster { Image(uiImage: poster).resizable().scaledToFill() } else { Color.black }
                }
                .allowsHitTesting(false)
                Button { touched(); model?.toggle() } label: {
                    Image(systemName: "play.circle.fill").font(.system(size: 54))
                        .symbolRenderingMode(.palette).foregroundStyle(.white, .black.opacity(0.45))
                }
                .buttonStyle(.plain).disabled(model == nil)
                .accessibilityLabel("Play")
            }
            VStack(spacing: 0) {
                HStack(spacing: 8, content: top).padding(8)
                Spacer(minLength: 0)
                if let model { VideoBar(model: model, touched: touched) }
            }
        }
    }

    private func touched() { started = true; focus += 1 }
}

/// The play bar: play or pause, 15 s back and on, the time, the scrubber and
/// the length.
struct VideoBar: View {
    let model: VideoModel
    let touched: () -> Void

    var body: some View {
        HStack(spacing: 10) {
            Button { touched(); model.toggle() } label: {
                Image(systemName: model.playing ? "pause.fill" : "play.fill").frame(width: 16)
            }
            .accessibilityLabel(model.playing ? "Pause" : "Play")
            Button { touched(); model.hop(-15) } label: { Image(systemName: "gobackward.15") }
                .accessibilityLabel("Back 15 seconds")
            Button { touched(); model.hop(15) } label: { Image(systemName: "goforward.15") }
                .accessibilityLabel("Forward 15 seconds")
            Text(Self.clock(model.time)).monospacedDigit()
            Slider(value: Binding(get: { model.time }, set: { touched(); model.seek(to: $0) }),
                   in: 0...max(model.duration, 0.1))
            Text(Self.clock(model.duration)).monospacedDigit()
        }
        .font(.caption.weight(.semibold)).foregroundStyle(.white).buttonStyle(.plain).tint(.white)
        .padding(.horizontal, 12).padding(.top, 14).padding(.bottom, 8)
        .background(LinearGradient(colors: [.clear, .black.opacity(0.75)], startPoint: .top, endPoint: .bottom)
            .allowsHitTesting(false))
    }

    static func clock(_ s: Double) -> String {
        let t = Int(s.isFinite ? max(0, s) : 0)
        return String(format: "%d:%02d", t / 60, t % 60)
    }
}

/// A round button on a video's corner: Full screen, Download (its percent
/// beside the arrow while the file comes down).
struct VideoNub: View {
    let symbol: String
    var text: String?
    let label: String
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 4) {
                Image(systemName: symbol)
                if let text { Text(text).monospacedDigit() }
            }
            .font(.caption.weight(.bold)).foregroundStyle(.white)
            .padding(.horizontal, text == nil ? 0 : 9)
            .frame(minWidth: 28, minHeight: 28)
            .background(.black.opacity(0.55), in: Capsule())
        }
        .buttonStyle(.plain).help(label).accessibilityLabel(label)
    }
}

/// A card's video over the whole screen, the same player going on where the
/// card left it; Done or Esc goes back. On the Mac the window goes into macOS
/// full screen with it and back out after. It reads no environment: Catalyst
/// builds a cover before the app's environment reaches it.
struct VideoFullScreen: View {
    let model: VideoModel
    let done: () -> Void
    @State private var wasFull = true
    @State private var started = true

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()
            VideoStage(model: model, poster: nil, started: $started, keysAtOnce: true) {
                Button("Done", action: done)
                    .font(.callout.weight(.semibold)).buttonStyle(.borderedProminent).tint(.black.opacity(0.6))
                    .keyboardShortcut(.cancelAction)
                Spacer()
            }
        }
        #if targetEnvironment(macCatalyst)
        .onAppear { wasFull = MacApp.fullScreen(true) }
        .onDisappear { if !wasFull { MacApp.fullScreen(false) } }
        #else
        // Turn the phone and the video fills it; Done turns the app back
        // upright.
        .onAppear { Self.turn(.allButUpsideDown) }
        .onDisappear { Self.turn(.portrait) }
        #endif
    }

    #if !targetEnvironment(macCatalyst)
    @MainActor static func turn(_ mask: UIInterfaceOrientationMask) {
        AppDelegate.orientations = mask
        for case let scene as UIWindowScene in UIApplication.shared.connectedScenes {
            scene.keyWindow?.rootViewController?.setNeedsUpdateOfSupportedInterfaceOrientations()
            scene.windows.forEach { $0.rootViewController?.presentedViewController?.setNeedsUpdateOfSupportedInterfaceOrientations() }
            if mask == .portrait { scene.requestGeometryUpdate(.iOS(interfaceOrientations: .portrait)) }
        }
    }
    #endif
}

/// The phone's Download for a card's video or picture: into Photos, as one
/// from the camera roll is. Asks for add-only access; false when it is
/// refused or Photos cannot take the file (a WebM, an SVG), and the Files
/// sheet offers it instead.
@MainActor
func saveToPhotos(_ file: URL, video: Bool) async -> Bool {
    #if targetEnvironment(macCatalyst)
    return false
    #else
    guard await PHPhotoLibrary.requestAuthorization(for: .addOnly) == .authorized else { return false }
    return (try? await PHPhotoLibrary.shared().performChanges {
        if video { _ = PHAssetChangeRequest.creationRequestForAssetFromVideo(atFileURL: file) }
        else { _ = PHAssetChangeRequest.creationRequestForAssetFromImage(atFileURL: file) }
    }) != nil
    #endif
}

/// A blob as a file Quick Look can open. Quick Look wants a file with the
/// real name; blobs are immutable, so one copy per ref in the temp dir is
/// right for the app's lifetime. An SVG goes as its drawn PNG: Quick Look
/// spins on the SVG itself.
@MainActor
func blobTempFile(_ ref: String, hub: HubClient) async -> URL? {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("blobs", isDirectory: true)
    var url = dir.appendingPathComponent(String(ref.split(separator: "/").last ?? "file"))
    if isSVGRef(ref) { url = url.deletingPathExtension().appendingPathExtension("png") }
    if FileManager.default.fileExists(atPath: url.path) { return url }
    guard let d = try? await pictureBlob(ref, hub: hub) else { return nil }
    try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    return (try? d.write(to: url, options: .atomic)) != nil ? url : nil
}

/// The name a blob is saved under: the link's [text] with the blob's
/// extension, else the blob's own name (its hash).
func blobFileName(_ ref: String, title: String) -> String {
    let t = title.trimmingCharacters(in: .whitespacesAndNewlines)
        .replacingOccurrences(of: "/", with: "-").replacingOccurrences(of: ":", with: "-")
    let own = String(ref.split(separator: "/").last ?? "file")
    return t.isEmpty ? own : t + "." + (own as NSString).pathExtension
}

/// Where a Download lands: ~/Downloads on the Mac, a temp folder the Files
/// sheet saves from on the phone.
func blobSaveDir() -> URL? {
    #if targetEnvironment(macCatalyst)
    return FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
    #else
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("saved", isDirectory: true)
    try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    return dir
    #endif
}

/// `name` in `dir`, or "name 2.ext", "name 3.ext" and so on when it is taken.
func freeFileURL(in dir: URL, name: String) -> URL {
    var url = dir.appendingPathComponent(name)
    let stem = url.deletingPathExtension().lastPathComponent, ext = url.pathExtension
    var n = 2
    while FileManager.default.fileExists(atPath: url.path) {
        url = dir.appendingPathComponent(ext.isEmpty ? "\(stem) \(n)" : "\(stem) \(n).\(ext)"); n += 1
    }
    return url
}

/// A card's Download for a picture or a linked file: the blob fetched with
/// the token and kept under `name` (a browser sent to the link has no token
/// and shows the hub's "unauthorized").
@MainActor
func saveBlob(_ ref: String, as name: String, hub: HubClient) async -> URL? {
    guard let d = try? await hub.blob(ref), let dir = blobSaveDir() else { return nil }
    let url = freeFileURL(in: dir, name: name)
    return (try? d.write(to: url, options: .withoutOverwriting)) != nil ? url : nil
}

/// The ref of a link into the hub's blobs (`…/api/v1/blobs/<ref>`), else nil.
func hubBlobRef(_ url: URL) -> String? {
    guard url.scheme == "https" || url.scheme == "http",
          let r = url.path.range(of: "/api/v1/blobs/") else { return nil }
    let ref = String(url.path[r.upperBound...])
    return ref.isEmpty || ref.contains("..") ? nil : ref
}

/// A link to a hub blob, clicked in a card. A browser has no token, so it
/// never goes there bare: the Mac saves it to ~/Downloads and opens it in
/// the Mac's own app for the type; the phone sends Safari the hub's URL with
/// a one-minute login code that sets the cookie (`/?code=…&next=`).
@MainActor
func openBlobLink(_ ref: String, hub: HubClient) async {
    #if targetEnvironment(macCatalyst)
    guard let file = await saveBlob(ref, as: blobFileName(ref, title: ""), hub: hub) else { return }
    if macOpensSaved(file) { _ = await UIApplication.shared.open(file) }
    #else
    await openBlobInSafari(ref, hub: hub)
    #endif
}

/// The kinds of file the Mac opens once saved: pictures, sound, video,
/// documents and pages. Anything else (a .command, .app, .pkg, .webloc) is
/// only saved, because opening it would run it.
func macOpensSaved(_ file: URL) -> Bool {
    ["png", "jpg", "jpeg", "gif", "heic", "webp", "svg", "pdf", "mp4", "mov", "m4v",
     "m4a", "mp3", "wav", "aac", "txt", "md", "csv", "json", "html", "htm"]
        .contains(file.pathExtension.lowercased())
}

/// Safari on the hub's own URL for a blob, logged in on the way with a
/// one-minute code, never the token.
@MainActor
func openBlobInSafari(_ ref: String, hub: HubClient) async {
    // No hub, no code: Safari could not reach the file either.
    guard let code = try? await hub.loginCode() else { return }
    var c = URLComponents(string: hub.baseURL)
    c?.path = "/"
    c?.queryItems = [URLQueryItem(name: "code", value: code), URLQueryItem(name: "next", value: "/api/v1/blobs/" + ref)]
    guard let url = c?.url else { return }
    _ = await UIApplication.shared.open(url)
}

/// Under a picture an agent put in a card: Full screen and Download, one
/// standard way a picture is shown (inline, full screen, one-click
/// download). Full screen is the lightbox on the Mac, Quick Look on the
/// phone; Download is ~/Downloads on the Mac, the Files sheet on the phone.
/// The console's twin is `pictureHTML` in ui.js.
struct PictureActions: View {
    @Environment(HubClient.self) private var hub
    @Environment(\.pictureSet) private var pictureSet
    let ref: String
    var title: String = ""
    @State private var saving = false
    @State private var saved: URL?
    @State private var failed = false
    @State private var exporting = false
    @State private var full: URL?

    var body: some View {
        HStack(spacing: 8) {
            Button("Full screen") {
                #if targetEnvironment(macCatalyst)
                MacLightbox.open(ref: ref, hub: hub, set: pictureSet)
                #else
                Task { full = await blobTempFile(ref, hub: hub) }
                #endif
            }
            Button(failed ? "Download failed, try again" : saved != nil ? BlobVideo.savedLabel
                   : saving ? "Downloading" : "Download") {
                Task {
                    saving = true; failed = false
                    saved = await saveBlob(ref, as: blobFileName(ref, title: title), hub: hub)
                    saving = false
                    if let saved { if !(await saveToPhotos(saved, video: false)) { exporting = true } } else { failed = true }
                }
            }
            .disabled(saving || saved != nil)
        }
        .font(.caption.weight(.semibold)).buttonStyle(.bordered)
        #if !targetEnvironment(macCatalyst)
        .quickLookPreview($full)
        .fileExporter(isPresented: $exporting, item: saved, contentTypes: [.image], defaultFilename: blobFileName(ref, title: title)) { _ in }
        #endif
    }
}

/// A face: the same authenticated, cached blob fetch as `BlobImage`, drawn as a
/// circle at a fixed diameter with initials in the same circle until (or
/// unless) the picture arrives — so a person with no photo leaves the layout
/// exactly where it was.
struct BlobAvatar: View {
    @Environment(HubClient.self) private var hub
    let ref: String?
    let initials: String
    var size: CGFloat = 40
    @State private var image: UIImage?

    var body: some View {
        Group {
            if let image {
                Image(uiImage: image).resizable().scaledToFill()
            } else {
                Text(initials)
                    .font(.system(size: size * 0.36, weight: .semibold))
                    .foregroundStyle(.tint)
                    .frame(width: size, height: size)
                    .background(.tint.opacity(0.14))
            }
        }
        .frame(width: size, height: size)
        .clipShape(Circle())
        .task(id: ref) {
            guard let ref else { return }
            if let c = BlobImage.cache.object(forKey: ref as NSString) { image = c; return }
            guard let d = try? await hub.blob(ref),
                  let img = await BlobImage.thumbnail(d, max: Int(size * 3)) else { return }
            BlobImage.cache.setObject(img, forKey: ref as NSString)
            image = img
        }
    }
}

#if targetEnvironment(macCatalyst)
extension View {
    /// A file dragged out of Finder lands anywhere on the chat — the empty
    /// "Ready when you are." pane, a session's messages, the composer — not
    /// only on the bar along the bottom, as the console's whole messages pane
    /// takes a drop (composer.js wireDrop). the owner 2026-10-05 23:17: two
    /// bank statements dragged onto the chat, "it won't let me". A drop of
    /// words stays words: only files are taken.
    func dropsFiles(into attachments: AttachmentDraft) -> some View {
        onDrop(of: [UTType.fileURL.identifier] + AttachmentDraft.fileTypes.map(\.identifier), isTargeted: nil) { providers in
            attachments.take(dropped: providers)
        }
    }
}
#endif
