#if targetEnvironment(macCatalyst)
import UIKit
import ImageIO

/// The console's lightbox (threads.js openImage / app.css .lightbox) for the
/// desktop app: a click on a picture in a chat covers the whole window with
/// a dark ground and the file as big as the window allows, a caption with
/// the file name and an "open the file" link under it; click anywhere (or
/// Esc) closes. One at a time. A window-wide overlay, not a sheet, so it
/// sits over the top bar and the composer the way the web one does (the owner
/// 2026-09-30: "I used to be able to click into an image to kind of enlarge
/// it so I can see what's going on").
///
/// The picture is decoded at the file's full size here, cached apart from
/// the cell thumbnails (`BlobImage.cache`) — the cell needs a few hundred
/// pixels, this needs them all, and neither should evict the other.
@MainActor
enum MacLightbox {
    static let full = NSCache<NSString, UIImage>()
    private static weak var current: LightboxView?

    /// The pictures the left and right arrow keys walk, and where in them
    /// the box is: a picture in a card brings every picture in that card's
    /// text, stopping at the ends. The console's twin is lightSet in
    /// threads.js.
    private static var set: [String] = []
    private static var at = -1
    private static weak var setHub: HubClient?

    static func open(ref: String, hub: HubClient, set pictures: [String] = []) {
        set = pictures
        at = pictures.firstIndex(of: ref) ?? -1
        setHub = hub
        show(ref: ref, hub: hub)
    }

    /// One picture on, or back; nothing past either end.
    static func step(_ d: Int) {
        guard at >= 0, let hub = setHub, set.indices.contains(at + d) else { return }
        at += d
        show(ref: set[at], hub: hub)
    }

    private static func show(ref: String, hub: HubClient) {
        close()
        guard let window = UIApplication.shared.connectedScenes
            .compactMap({ ($0 as? UIWindowScene)?.keyWindow ?? ($0 as? UIWindowScene)?.windows.first })
            .first else { return }
        let name = String(ref.split(separator: "/").last ?? "image")
        let box = LightboxView(name: name)
        box.frame = window.bounds
        box.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        window.addSubview(box)
        box.becomeFirstResponder()
        current = box
        if let img = full.object(forKey: ref as NSString) { box.show(img) }
        Task {
            guard let data = try? await hub.blob(ref) else { box.fail(); return }
            box.data = data
            if box.image == nil {
                // An SVG is drawn to a PNG first (pictureBlob); "open the
                // file" still hands over the SVG itself.
                guard let pic = isSVGRef(ref) ? try? await pictureBlob(ref, hub: hub) : data,
                      let img = await decodeFull(pic) else { box.fail(); return }
                full.setObject(img, forKey: ref as NSString)
                box.show(img)
            }
        }
    }

    /// A file on this Mac: the same box,
    /// no hub between.
    static func open(file url: URL) {
        at = -1
        close()
        guard let window = UIApplication.shared.connectedScenes
            .compactMap({ ($0 as? UIWindowScene)?.keyWindow ?? ($0 as? UIWindowScene)?.windows.first })
            .first else { return }
        let box = LightboxView(name: url.lastPathComponent)
        box.frame = window.bounds
        box.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        window.addSubview(box)
        box.becomeFirstResponder()
        current = box
        let key = url.path as NSString
        if let img = full.object(forKey: key) { box.show(img) }
        Task {
            guard let data = try? Data(contentsOf: url) else { box.fail(); return }
            box.data = data
            if box.image == nil {
                guard let img = await decodeFull(data) else { box.fail(); return }
                full.setObject(img, forKey: key)
                box.show(img)
            }
        }
    }

    /// A picture not sent yet (the chip in a composer's strip, AttachBar):
    /// the same box, straight from memory. "open the file" writes it out as
    /// a JPEG first.
    static func open(image: UIImage, name: String) {
        at = -1
        close()
        guard let window = UIApplication.shared.connectedScenes
            .compactMap({ ($0 as? UIWindowScene)?.keyWindow ?? ($0 as? UIWindowScene)?.windows.first })
            .first else { return }
        let box = LightboxView(name: name)
        box.frame = window.bounds
        box.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        window.addSubview(box)
        box.becomeFirstResponder()
        current = box
        box.show(image)
        box.data = image.jpegData(compressionQuality: 0.9)
    }

    static func close() {
        current?.resignFirstResponder()
        current?.removeFromSuperview()
        current = nil
    }

    /// A screenshot run (ops/mac-screens.sh, LIFE_SHOT) can ask for the
    /// lightbox open on a picture: LIFE_SHOT_IMAGE=1 takes the first picture
    /// that loads, LIFE_SHOT_IMAGE=<suffix of a ref> that one.
    static func openIfShotAsks(ref: String, hub: HubClient) {
        guard current == nil,
              let want = ProcessInfo.processInfo.environment["LIFE_SHOT_IMAGE"], !want.isEmpty,
              want == "1" || ref.hasSuffix(want) else { return }
        open(ref: ref, hub: hub)
    }

    /// Every pixel of the file, EXIF-rotated, decoded off the main actor.
    /// Uploads from the app are at most 1600 px a side (AttachmentDraft.jpeg),
    /// a Mac screenshot 2880×1800: tens of megabytes at worst, fine here.
    nonisolated static func decodeFull(_ data: Data) async -> UIImage? {
        await Task.detached(priority: .userInitiated) {
            guard let src = CGImageSourceCreateWithData(data as CFData, nil) else { return nil }
            let props = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as? [CFString: Any]
            let w = props?[kCGImagePropertyPixelWidth] as? Int ?? 0
            let h = props?[kCGImagePropertyPixelHeight] as? Int ?? 0
            let opts: [CFString: Any] = [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceCreateThumbnailWithTransform: true,
                kCGImageSourceShouldCacheImmediately: true,
                kCGImageSourceThumbnailMaxPixelSize: max(w, h, 1),
            ]
            guard let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
            return UIImage(cgImage: cg)
        }.value
    }
}

/// app.css .lightbox, in UIKit: rgba(0,0,0,.86) ground, the picture inside
/// 24 pt of padding and above a 90 pt band for the caption, white behind it
/// (a transparent PNG reads), 8 pt corners, a soft shadow; caption #e8eaee
/// 12.5 pt with the link in #9ec1ff. The image view is sized by hand to the
/// fitted picture so the white and the corners hug the picture, not the
/// letterbox an aspect-fit view would leave.
final class LightboxView: UIView, UIGestureRecognizerDelegate {
    private let imageView = UIImageView()
    private let spinner = UIActivityIndicatorView(style: .large)
    private let caption = UILabel()
    private let openLink = UIButton(type: .custom)
    private lazy var cap = UIStackView(arrangedSubviews: [caption, openLink])
    private let name: String
    var data: Data?
    var image: UIImage? { imageView.image }

    init(name: String) {
        self.name = name
        super.init(frame: .zero)
        backgroundColor = UIColor(white: 0, alpha: 0.86)

        imageView.contentMode = .scaleAspectFit
        imageView.backgroundColor = .white
        imageView.layer.cornerRadius = 8
        imageView.layer.masksToBounds = true
        imageView.isHidden = true
        addSubview(imageView)
        // The shadow needs a layer that does not clip: a sibling under the picture.
        shadow.backgroundColor = .clear
        shadow.layer.shadowColor = UIColor.black.cgColor
        shadow.layer.shadowOpacity = 0.5
        shadow.layer.shadowRadius = 20
        shadow.layer.shadowOffset = CGSize(width: 0, height: 10)
        insertSubview(shadow, belowSubview: imageView)

        spinner.color = .white
        spinner.startAnimating()
        addSubview(spinner)

        caption.text = name
        caption.font = .systemFont(ofSize: 12.5)
        caption.textColor = UIColor(red: 0xe8 / 255, green: 0xea / 255, blue: 0xee / 255, alpha: 1)
        // A bare link, not a Mac push button (`.system` draws a bordered one
        // on Catalyst).
        openLink.setTitle("open the file", for: .normal)
        openLink.titleLabel?.font = .systemFont(ofSize: 12.5)
        openLink.setTitleColor(UIColor(red: 0x9e / 255, green: 0xc1 / 255, blue: 0xff / 255, alpha: 1), for: .normal)
        openLink.addTarget(self, action: #selector(openFile), for: .touchUpInside)
        cap.axis = .horizontal
        cap.spacing = 14
        cap.alignment = .center
        addSubview(cap)

        let tap = UITapGestureRecognizer(target: self, action: #selector(closeTapped))
        tap.delegate = self
        addGestureRecognizer(tap)
        // A mouse has no pinch: a double-click on the picture goes to Actual
        // size where the pointer is, and back to fitted.
        let twice = UITapGestureRecognizer(target: self, action: #selector(doubleTapped(_:)))
        twice.numberOfTapsRequired = 2
        twice.delegate = self
        addGestureRecognizer(twice)
        tap.require(toFail: twice)
        // A trackpad pinch zooms about the pointer; a click-drag or a
        // two-finger scroll moves the zoomed picture, inside the window.
        let pinch = UIPinchGestureRecognizer(target: self, action: #selector(pinched(_:)))
        pinch.delegate = self
        addGestureRecognizer(pinch)
        let pan = UIPanGestureRecognizer(target: self, action: #selector(panned(_:)))
        pan.allowedScrollTypesMask = .all
        pan.delegate = self
        addGestureRecognizer(pan)

        // Preview's controls on top: −, the percent, +, Fit, Actual size;
        // ⌘−, ⌘+ and ⌘0 do the same.
        bar.axis = .horizontal
        bar.spacing = 4
        bar.alignment = .center
        bar.isLayoutMarginsRelativeArrangement = true
        bar.directionalLayoutMargins = NSDirectionalEdgeInsets(top: 4, leading: 8, bottom: 4, trailing: 8)
        bar.backgroundColor = UIColor(white: 0.16, alpha: 0.92)
        bar.layer.cornerRadius = 10
        percent.font = .monospacedDigitSystemFont(ofSize: 13, weight: .medium)
        percent.textColor = UIColor(white: 0.9, alpha: 1)
        percent.textAlignment = .center
        percent.widthAnchor.constraint(equalToConstant: 52).isActive = true
        for (title, act) in [("−", #selector(zoomOut)), ("", nil), ("+", #selector(zoomIn)), ("Fit", #selector(zoomFit)), ("Actual size", #selector(zoomActual))] as [(String, Selector?)] {
            guard let act else { bar.addArrangedSubview(percent); continue }
            let font = UIFont.systemFont(ofSize: title.count == 1 ? 18 : 13, weight: .medium)
            var c = UIButton.Configuration.plain()
            c.title = title
            c.titleTextAttributesTransformer = UIConfigurationTextAttributesTransformer { var a = $0; a.font = font; return a }
            c.contentInsets = NSDirectionalEdgeInsets(top: 4, leading: 10, bottom: 4, trailing: 10)
            let b = UIButton(configuration: c)
            b.configurationUpdateHandler = { b in b.configuration?.baseForegroundColor = b.isHighlighted ? UIColor(white: 1, alpha: 0.5) : .white }
            b.addTarget(self, action: act, for: .touchUpInside)
            bar.addArrangedSubview(b)
        }
        bar.isHidden = true
        addSubview(bar)
        // Laid out by constraints: measured by hand before its buttons had
        // resolved, the bar came up too narrow, the percent squeezed out and
        // the + half under Fit.
        bar.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([bar.centerXAnchor.constraint(equalTo: centerXAnchor),
                                     bar.topAnchor.constraint(equalTo: topAnchor, constant: 14)])
    }
    private let bar = UIStackView()
    private let percent = UILabel()
    /// 1 = fitted to the window; `shift` moves the picture's centre off the
    /// fitted one, in points.
    private var zoom: CGFloat = 1
    private var shift = CGPoint.zero
    private var fitted = CGRect.zero
    private let shadow = UIView()

    required init?(coder: NSCoder) { fatalError("init(coder:) is not supported") }

    func show(_ img: UIImage) {
        imageView.image = img
        imageView.isHidden = false
        spinner.stopAnimating()
        spinner.isHidden = true
        setNeedsLayout()
    }

    func fail() {
        spinner.stopAnimating()
        spinner.isHidden = true
        caption.text = "\(name) — photo unavailable"
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        spinner.center = CGPoint(x: bounds.midX, y: bounds.midY)
        let capSize = cap.systemLayoutSizeFitting(UIView.layoutFittingCompressedSize)
        guard let img = imageView.image, img.size.width > 0, img.size.height > 0 else {
            cap.frame = CGRect(x: ((bounds.width - capSize.width) / 2).rounded(), y: bounds.midY + 40,
                               width: capSize.width, height: capSize.height)
            return
        }
        // max-width: 96vw; max-height: calc(100vh - 90px). Like the browser,
        // one point per pixel of the file and no larger — a 1600 px upload
        // fills a 1280 pt window, a 600 px one sits at 600 pt.
        let natural = CGSize(width: img.size.width * img.scale, height: img.size.height * img.scale)
        // 56 pt more at the top for the zoom bar.
        let room = CGSize(width: bounds.width * 0.96, height: bounds.height - 90 - 56)
        let k = min(1, room.width / natural.width, room.height / natural.height)
        let size = CGSize(width: (natural.width * k).rounded(), height: (natural.height * k).rounded())
        // The picture and its caption as one column with a 10 pt gap, centred under the bar.
        let block = size.height + 10 + capSize.height
        let y = (56 + (bounds.height - 56 - block) / 2).rounded()
        fitted = CGRect(x: ((bounds.width - size.width) / 2).rounded(), y: y, width: size.width, height: size.height)
        cap.frame = CGRect(x: ((bounds.width - capSize.width) / 2).rounded(), y: fitted.maxY + 10,
                           width: capSize.width, height: capSize.height)
        placeImage()
    }

    /// The fitted frame grown by `zoom` about its centre, then moved by
    /// `shift`, kept so a picture wider than the window never leaves a gap at
    /// an edge and a narrower one stays centred on that axis.
    private func placeImage() {
        if zoom <= 1 { zoom = 1; shift = .zero }
        let w = fitted.width * zoom, h = fitted.height * zoom
        func clamp(_ v: CGFloat, _ size: CGFloat, _ room: CGFloat, _ mid: CGFloat, _ fitMid: CGFloat) -> CGFloat {
            // Centre offset from the fitted centre that keeps [mid ± room/2] covered.
            // Smaller than the window on this axis: it stays where it is
            // inside the window, so a light pinch never jumps it by the
            // caption's room and no edge of it leaves the window.
            guard size > room else {
                let slack = (room - size) / 2
                return min(max(v, mid - slack - fitMid), mid + slack - fitMid)
            }
            let lo = mid + room / 2 - size / 2 - fitMid, hi = mid - room / 2 + size / 2 - fitMid
            return min(max(v, lo), hi)
        }
        shift.x = clamp(shift.x, w, bounds.width, bounds.midX, fitted.midX)
        shift.y = clamp(shift.y, h, bounds.height, bounds.midY, fitted.midY)
        imageView.frame = CGRect(x: fitted.midX + shift.x - w / 2, y: fitted.midY + shift.y - h / 2, width: w, height: h)
        shadow.frame = imageView.frame
        shadow.layer.shadowPath = UIBezierPath(roundedRect: shadow.bounds, cornerRadius: 8).cgPath
        cap.isHidden = zoom > 1
        // The percent is of the file's own pixels, as Preview counts it.
        let natural = image.map { $0.size.width * $0.scale } ?? 0
        percent.text = natural > 0 && fitted.width > 0 ? "\(Int((fitted.width * zoom / natural * 100).rounded()))%" : ""
        bar.isHidden = image == nil
        bringSubviewToFront(bar)
    }

    /// To `z` (1 = fitted, at most 12) about `p`: the point under it stays put.
    private func zoomTo(_ z: CGFloat, about p: CGPoint) {
        let z = min(max(z, 1), 12)
        let c = CGPoint(x: fitted.midX + shift.x, y: fitted.midY + shift.y)
        let r = z / zoom
        shift = CGPoint(x: p.x + (c.x - p.x) * r - fitted.midX, y: p.y + (c.y - p.y) * r - fitted.midY)
        zoom = z
        placeImage()
    }

    // A pinch at half strength: the full gesture zooms in too fast.
    @objc private func pinched(_ g: UIPinchGestureRecognizer) {
        guard image != nil, g.state == .changed || g.state == .ended else { return }
        zoomTo(zoom * pow(g.scale, 0.5), about: g.location(in: self))
        g.scale = 1
    }

    // A click-drag moves the picture with the pointer; a two-finger scroll
    // (no touches) comes in small steps, so it moves 2.5 times as far.
    @objc private func panned(_ g: UIPanGestureRecognizer) {
        guard zoom > 1 else { return }
        let t = g.translation(in: self), k: CGFloat = g.numberOfTouches == 0 ? 2.5 : 1
        shift.x += t.x * k
        shift.y += t.y * k
        g.setTranslation(.zero, in: self)
        placeImage()
    }

    private var middle: CGPoint { CGPoint(x: bounds.midX, y: bounds.midY) }
    // A step of one and a half: a tall page fitted at 12% is readable in
    // four clicks, not eight.
    @objc private func zoomIn() { zoomTo(zoom * 1.5, about: middle) }
    @objc private func zoomOut() { zoomTo(zoom / 1.5, about: middle) }
    @objc private func zoomFit() { zoomTo(1, about: middle) }
    /// One pixel of the file to a point; a picture already that size stays fitted.
    @objc private func zoomActual() { actualSize(about: middle) }
    private func actualSize(about p: CGPoint) {
        guard let img = image, fitted.width > 0 else { return }
        zoomTo(img.size.width * img.scale / fitted.width, about: p)
    }
    @objc private func doubleTapped(_ g: UITapGestureRecognizer) {
        if zoom > 1 { zoomFit() } else { actualSize(about: g.location(in: self)) }
    }

    // A click anywhere but the link closes (the web's `e.target.tagName !== 'A'`);
    // on a zoomed picture it does not, so a look around never loses it. Nor
    // does a click on the zoom bar or just beside it: a near miss of the +
    // closed the picture.
    func gestureRecognizer(_ g: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        if touch.view is UIControl { return false }
        let p = touch.location(in: self)
        if let t = g as? UITapGestureRecognizer {
            if !bar.isHidden, bar.frame.insetBy(dx: -24, dy: -14).contains(p) { return false }
            if t.numberOfTapsRequired == 2 { return image != nil && imageView.frame.contains(p) }
            if zoom > 1 { return !imageView.frame.contains(p) }
        }
        return true
    }
    func gestureRecognizer(_ g: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith o: UIGestureRecognizer) -> Bool {
        !(g is UITapGestureRecognizer || o is UITapGestureRecognizer)
    }
    @objc private func closeTapped() { MacLightbox.close() }

    // Esc, left and right arrow, and the zoom keys, while the overlay is up.
    override var canBecomeFirstResponder: Bool { true }
    override var keyCommands: [UIKeyCommand]? {
        [UIKeyCommand(input: UIKeyCommand.inputEscape, modifierFlags: [], action: #selector(escape)),
         UIKeyCommand(input: UIKeyCommand.inputLeftArrow, modifierFlags: [], action: #selector(stepBack)),
         UIKeyCommand(input: UIKeyCommand.inputRightArrow, modifierFlags: [], action: #selector(stepOn)),
         UIKeyCommand(input: "=", modifierFlags: .command, action: #selector(zoomIn)),
         UIKeyCommand(input: "+", modifierFlags: .command, action: #selector(zoomIn)),
         UIKeyCommand(input: "-", modifierFlags: .command, action: #selector(zoomOut)),
         UIKeyCommand(input: "0", modifierFlags: .command, action: #selector(zoomFit))]
            .map { $0.wantsPriorityOverSystemBehavior = true; return $0 }
    }
    @objc private func escape() { MacLightbox.close() }
    @objc private func stepBack() { MacLightbox.step(-1) }
    @objc private func stepOn() { MacLightbox.step(1) }

    /// "open the file": the blob under its own name in the temp dir, handed
    /// to the Mac (Preview, or whatever owns the extension) — the same road
    /// as a document chip's Quick Look copy (BlobDocument.fetch).
    @objc private func openFile() {
        guard let data, macOpensSaved(URL(fileURLWithPath: name)) else { return }
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("blobs", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let url = dir.appendingPathComponent(name)
        guard (try? data.write(to: url, options: .atomic)) != nil else { return }
        UIApplication.shared.open(url)
    }
}
#endif
