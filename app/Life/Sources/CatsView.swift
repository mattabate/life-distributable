import SwiftUI

// The home's litter robots and cats, opened from the Cats card under the
// data sources on Configuration. They belong to another hub, the one the
// cats link reaches (shared/api.md, "Cats through a link"): the one read goes
// to this hub's own /api/v1/cats, which passes it on, so the phone never
// talks to that hub itself. Read-only: nothing here writes. The console's
// twin is views/cats.js.

struct CatsView: View {
    @Environment(HubClient.self) private var hub
    @State private var load = HubLoad<CatsReport>()

    var body: some View {
        List {
            HubLoadStatus(load: load)
            if let d = load.value {
                if d.configured == false {
                    Section { Text("No litter robots set up on that hub yet.").foregroundStyle(.secondary) }
                } else {
                    let cats = d.cats ?? []
                    Section {
                        if cats.isEmpty { Text("No cats shared.").foregroundStyle(.secondary) }
                        ForEach(cats) { cat($0) }
                    } header: {
                        Text("Cats")
                    } footer: {
                        Text("Visits a day over the last 10 days; the bars are each day, oldest first.")
                    }
                    let robots = d.robots ?? []
                    Section("Robots") {
                        if robots.isEmpty { Text("No robots shared.").foregroundStyle(.secondary) }
                        ForEach(robots) { robot($0) }
                    }
                }
            }
        }
        .navigationTitle("Cats")
        .navigationBarTitleDisplayMode(.inline)
        .askButton()
        .hubTask(load) { try await hub.cats() }
    }

    // MARK: rows

    private func cat(_ c: CatPet) -> some View {
        HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 1) {
                Text(c.name).lineLimit(1)
                Text(catLine(c)).font(.caption).foregroundStyle(.secondary).lineLimit(2)
            }
            Spacer(minLength: 0)
            bars(Array((c.days ?? []).suffix(10)))
        }
    }

    /// The last 10 days of visits, oldest first, each bar against the busiest day.
    private func bars(_ days: [CatDay]) -> some View {
        let top = Double(max(1, days.map(\.visits).max() ?? 1))
        return HStack(alignment: .bottom, spacing: 2) {
            ForEach(Array(days.enumerated()), id: \.offset) { _, d in
                RoundedRectangle(cornerRadius: 1)
                    .fill(Color(hex: "#0D9488"))
                    .frame(width: 5, height: d.visits > 0 ? max(2, 22 * Double(d.visits) / top) : 1)
                    .accessibilityLabel("\(d.day): \(d.visits) \(d.visits == 1 ? "visit" : "visits")")
            }
        }
        .frame(height: 22, alignment: .bottom)
    }

    private func robot(_ r: CatRobot) -> some View {
        let off = r.online == false
        return VStack(alignment: .leading, spacing: 2) {
            HStack {
                Text(r.name).lineLimit(1)
                Text([off ? "offline" : "online", off ? nil : r.state].compactMap { $0 }.joined(separator: " · "))
                    .font(.caption).foregroundStyle(.secondary)
                Spacer(minLength: 0)
                if let at = r.at { Text("as of " + shortAgo(at)).font(.caption).foregroundStyle(.secondary) }
            }
            HStack(spacing: 0) {
                Text("Litter \(pct(r.litter_pct)) · Drawer \(pct(r.drawer_pct))")
                if r.drawer_full == true { Text(" · drawer full").foregroundStyle(.red) }
                Text(" · \((r.clean_cycles ?? 0).formatted()) clean cycles").foregroundStyle(.secondary)
            }
            .font(.caption)
            .lineLimit(1)
        }
    }

    // MARK: words

    private func one(_ v: Double?) -> String { String(format: "%.1f", v ?? 0) }
    private func pct(_ v: Double?) -> String { "\(Int((v ?? 0).rounded()))%" }

    /// The console's catsCatLine: pounds, visits a day, the last visit.
    private func catLine(_ c: CatPet) -> String {
        var bits: [String] = []
        if let p = c.pounds { bits.append(one(p) + " lb") }
        bits.append(one(c.visits_per_day) + " visits a day")
        if let v = c.last_visit { bits.append("last visit " + shortAgo(v)) }
        return bits.joined(separator: " · ")
    }
}
