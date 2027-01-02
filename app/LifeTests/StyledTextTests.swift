// A long numbered list must draw to its last line (a card opened to its full
// height, its words stopped at "10." and the rest of the box was blank). The
// text view is the one SelectableText makes: not scrolling, sized to its
// text, drawn into a picture and read for ink.
import XCTest
import SwiftUI
@testable import Life

@MainActor
final class StyledTextTests: XCTestCase {
    /// How far down the view the last drawn pixel sits, 0...1.
    private func inkDepth(_ text: String, width: CGFloat = 330) -> CGFloat {
        let v = UITextView()
        v.isEditable = false
        v.isScrollEnabled = false
        v.backgroundColor = .clear
        v.textContainerInset = .zero
        v.textContainer.lineFragmentPadding = 0
        v.attributedText = StyledText(text: text, color: .black).build(text)
        let h = ceil(v.sizeThatFits(CGSize(width: width, height: 100_000)).height)
        guard let scene = UIApplication.shared.connectedScenes.compactMap({ $0 as? UIWindowScene }).first else { return 0 }
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: width, height: h)
        v.frame = window.bounds
        window.addSubview(v)
        window.isHidden = false
        v.layoutIfNeeded()
        let f = UIGraphicsImageRendererFormat(); f.scale = 1; f.opaque = false
        let img = UIGraphicsImageRenderer(size: v.bounds.size, format: f).image { _ in
            v.drawHierarchy(in: v.bounds, afterScreenUpdates: true)
        }
        guard let cg = img.cgImage, let data = cg.dataProvider?.data, let p = CFDataGetBytePtr(data) else { return 0 }
        let alpha = cg.alphaInfo == .premultipliedFirst || cg.alphaInfo == .first ? 0 : 3
        var last = 0
        for y in 0..<cg.height {
            for x in 0..<cg.width where p[y * cg.bytesPerRow + x * 4 + alpha] > 40 { last = y; break }
        }
        return CGFloat(last) / CGFloat(max(cg.height, 1))
    }

    func testAListPastNineItemsDrawsToItsEnd() {
        let items = (1...13).map { "\($0). Fixed: a card is read out once, and the words after it stay." }
        let text = "**First**\n" + items.joined(separator: "\n") + "\n\n**Smaller**\nThe last line of the card."
        XCTAssertGreaterThan(inkDepth(text), 0.9)
    }

    func testAShortListDrawsToItsEnd() {
        let text = (1...9).map { "\($0). One line." }.joined(separator: "\n") + "\n\nThe last line."
        XCTAssertGreaterThan(inkDepth(text), 0.9)
    }
}

/// A card's steps on the phone: the buttons sit under the words, never beside
/// them.
@MainActor
final class CardStepsTests: XCTestCase {
    private let words = [
        "Take the old router off the shelf and note the name on it (5 min)",
        "Plug the new one into the wall socket by the desk and wait for the light to turn white, which can take a while (10 min)",
        "Join its network from the phone; the password is on the card in the box, fine to change later (2 min)",
        "Put the old router in the recycling bag (3 min)",
    ]

    private func list(_ steps: [CalStep], armed: [Int: String] = [:]) -> some View {
        CalStepsList(calID: "cal-test", steps: steps, stage: StepStage(armed: armed, arm: { _, _ in }))
            .environment(HubClient())
    }

    private func height(_ v: some View, _ width: CGFloat) -> CGFloat {
        UIHostingController(rootView: v).sizeThatFits(in: CGSize(width: width, height: 3000)).height
    }

    /// 343 is the card's inside on a 393-point phone.
    func testButtonsSitUnderTheWords() {
        let short = height(list([CalStep(n: 1, title: "Go", state: "open", mark: "todo")]), 343)
        let closed = height(list([CalStep(n: 1, title: "Go", state: "done", mark: "done")]), 343)
        XCTAssertGreaterThan(short, closed + 25, "the buttons have a line of their own")
        // The whole row is the words': this one takes two lines, not five.
        let long = height(list([CalStep(n: 1, title: words[0], state: "open", mark: "todo")]), 343)
        XCTAssertLessThan(long, short + 25)
        // A pick changes the colours only: the button line keeps its height.
        let shortPicked = height(list([CalStep(n: 1, title: "Go", state: "open", mark: "todo")], armed: [1: "done"]), 343)
        XCTAssertEqual(shortPicked, short, accuracy: 0.5)
        let picked = height(list([CalStep(n: 1, title: words[0], state: "open", mark: "todo")], armed: [1: "done"]), 343)
        XCTAssertEqual(picked, long, accuracy: 0.5)
    }

    /// The card as a picture in the test result, to look at.
    func testStepsShot() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        var steps = words.enumerated().map { CalStep(n: $0.offset + 1, title: $0.element, state: "open", mark: "todo") }
        steps[0].state = "done"; steps[0].mark = "done"
        let card = Card(tint: .red, mark: "hand.raised.fill", caption: "do", title: "Set up the new router",
                        text: "Four steps, about 20 minutes.",
                        extra: AnyView(list(steps, armed: [2: "done", 3: "wont"])), extraShown: true)
            .environment(HubClient()).background(Color(.systemBackground))
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 393, height: height(card, 393) + 120)
        window.rootViewController = UIHostingController(rootView: card)
        window.isHidden = false
        window.layoutIfNeeded()
        RunLoop.main.run(until: .now + 1)
        let img = UIGraphicsImageRenderer(size: window.bounds.size).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
        }
        let shot = XCTAttachment(image: img)
        shot.name = "card-steps"
        shot.lifetime = .keepAlways
        add(shot)
    }
}

/// An open card's buttons stay on one line on the phone: a card with four or
/// five is as tall as a card with one.
@MainActor
final class CardButtonRowTests: XCTestCase {
    private let sets: [(title: String, tint: Color, words: [String])] = [
        ("Renew the library card before Friday.", .red, ["I did this", "Won't do", "Reply", "Dismiss"]),
        ("A new build is ready to install.", .teal, ["Installed", "Won't install", "Reply", "Dismiss"]),
        ("No reply yet. Do you want to nudge?", .red, ["Nudge", "Wait 7 days", "Drop", "Reply", "Dismiss"]),
    ]

    private func card(_ i: Int, _ words: [String], armed: String? = nil) -> Card {
        Card(tint: sets[i].tint, mark: "circle", caption: "DO", title: sets[i].title,
             buttons: words.map { CardButton(label: $0, primary: $0 == armed) })
    }

    private func height(_ v: some View, _ width: CGFloat) -> CGFloat {
        UIHostingController(rootView: v).sizeThatFits(in: CGSize(width: width, height: 2000)).height
    }

    func testButtonsStayOnOneLine() {
        for width in [393.0, 402.0, 440.0] {
            for (i, s) in sets.enumerated() {
                let one = height(card(i, [s.words[0]]), width)
                XCTAssertEqual(height(card(i, s.words), width), one, accuracy: 1, "\(s.words) wraps at \(width)")
                XCTAssertEqual(height(card(i, s.words, armed: s.words[1]), width), one, accuracy: 1, "armed \(s.words) wraps at \(width)")
            }
        }
        // The measure sees a wrap: words too wide for any one line get a second.
        let long = ["Installed on this Mac", "Won't install it", "Reply to them", "Dismiss"]
        XCTAssertGreaterThan(height(card(0, long), 393), height(card(0, [long[0]]), 393) + 10)
    }

    /// The same cards as a picture in the test result, to look at.
    func testCardShot() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let list = VStack(spacing: 10) {
            card(0, sets[0].words)
            card(1, sets[1].words)
            card(2, sets[2].words)
            card(2, sets[2].words, armed: "Wait 7 days")
        }.background(Color(.systemBackground))
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 393, height: height(list, 393) + 120)
        window.rootViewController = UIHostingController(rootView: list)
        window.isHidden = false
        window.layoutIfNeeded()
        RunLoop.main.run(until: .now + 1)
        let img = UIGraphicsImageRenderer(size: window.bounds.size).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
        }
        let shot = XCTAttachment(image: img)
        shot.name = "card-buttons"
        shot.lifetime = .keepAlways
        add(shot)
    }
}
