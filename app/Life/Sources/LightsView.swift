import SwiftUI

// The home's bulbs and smart plugs, opened from the Lights card under the
// data sources on Configuration. They belong to another hub, the one the
// lights link reaches (shared/api.md, "Lights through a link"): every read
// and every switch goes to this hub's own /api/v1/lights and /plugs, which
// pass it on, so the phone never talks to that hub itself. The console's twin
// is views/lights.js. The day schedules are shown, not edited here: they are
// set in words ("the heater on from six to eight"), by a session's
// `lifectl lights schedule` or `lifectl plugs schedule`.

struct LightsData: Sendable {
    var lights: LightsList
    var plugs: PlugsList?
    var lightDays: LightDays?
    var plugDays: LightDays?
}

struct LightsView: View {
    @Environment(HubClient.self) private var hub
    @State private var load = HubLoad<LightsData>()
    /// The last switch's trouble, one line at the top; nil when it went.
    @State private var failed: String?
    /// A dimming being dragged, by bulb; sent when the finger lifts.
    @State private var dims: [String: Double] = [:]

    var body: some View {
        List {
            HubLoadStatus(load: load)
            if let failed { Section { ErrorBanner(message: failed) } }
            if let d = load.value {
                Section("Bulbs") {
                    let bulbs = d.lights.bulbs ?? []
                    if bulbs.isEmpty { Text("No bulbs shared.").foregroundStyle(.secondary) }
                    ForEach(bulbs) { bulb($0, colors: d.lights.colors ?? []) }
                }
                Section("Plugs") {
                    let plugs = d.plugs?.plugs ?? []
                    if plugs.isEmpty { Text(d.plugs == nil ? "Plugs are not shared." : "No plugs shared.").foregroundStyle(.secondary) }
                    ForEach(plugs) { plug($0) }
                }
                let days = (d.lightDays?.schedules ?? []) + (d.plugDays?.schedules ?? [])
                Section {
                    if days.isEmpty { Text("Nothing on a schedule.").foregroundStyle(.secondary) }
                    ForEach(days, id: \.self) { day($0) }
                } header: {
                    Text("The day")
                } footer: {
                    Text("Ask in a session to change one, such as \"the heater on from six to eight\".")
                }
            }
        }
        .navigationTitle("Lights")
        .navigationBarTitleDisplayMode(.inline)
        .askButton()
        .hubTask(load) { try await fetch() }
    }

    /// The bulbs are required (no lights link is the page's error); the
    /// plugs and both days are that hub's, and may not be shared yet.
    private func fetch() async throws -> LightsData {
        async let p = try? hub.plugs()
        async let ld = try? hub.lightDays()
        async let pd = try? hub.plugDays()
        let l = try await hub.lights()
        return LightsData(lights: l, plugs: await p, lightDays: await ld, plugDays: await pd)
    }

    // MARK: rows

    private func bulb(_ b: LightBulb, colors: [String]) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Toggle(isOn: Binding(get: { b.on ?? false }, set: { on in send { try await hub.setLights(b.name, off: !on) } })) {
                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 7) {
                        Circle().fill(swatch(b)).frame(width: 9, height: 9)
                        Text(b.name).lineLimit(1)
                    }
                    Text(bulbLine(b)).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
            }
            .disabled(b.online == false)
            if b.on == true, b.online != false {
                HStack(spacing: 10) {
                    Image(systemName: "sun.min").foregroundStyle(.secondary)
                    Slider(value: Binding(get: { dims[b.name] ?? Double(b.dimming ?? 100) }, set: { dims[b.name] = $0 }), in: 10...100, step: 5) { editing in
                        guard !editing, let v = dims[b.name] else { return }
                        send { try await hub.setLights(b.name, dimming: Int(v)) }
                    }
                    Image(systemName: "sun.max").foregroundStyle(.secondary)
                    if !colors.isEmpty {
                        Menu {
                            ForEach(colors, id: \.self) { c in Button(c) { send { try await hub.setLights(b.name, color: c) } } }
                        } label: {
                            Image(systemName: "paintpalette")
                        }
                    }
                }
                .font(.footnote)
            }
        }
    }

    private func plug(_ p: HomePlug) -> some View {
        Toggle(isOn: Binding(get: { p.on ?? false }, set: { on in send { try await hub.setPlug(p.name, on: on) } })) {
            VStack(alignment: .leading, spacing: 1) {
                Text(p.name).lineLimit(1)
                Text([p.room, p.online == false ? "offline" : nil].compactMap { $0 }.joined(separator: " · "))
                    .font(.caption).foregroundStyle(.secondary).lineLimit(1)
            }
        }
        .disabled(p.online == false)
    }

    /// One room's or one thing's day: its slots in order, one line each.
    private func day(_ d: LightDay) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(d.which).font(.subheadline.weight(.semibold))
            ForEach(Array(d.slots.enumerated()), id: \.offset) { _, s in
                Text(slotLine(s)).font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    // MARK: words

    private func bulbLine(_ b: LightBulb) -> String {
        if b.online == false { return [b.room, "offline"].compactMap { $0 }.joined(separator: " · ") }
        var bits: [String] = []
        if let r = b.room { bits.append(r) }
        if b.on == true {
            if let s = b.scene_name ?? b.scene.map({ "scene \($0)" }) { bits.append(s) } else if let c = b.color { bits.append(c) } else if let t = b.temp { bits.append("\(t)K") }
            if let d = b.dimming { bits.append("\(d)%") }
        } else {
            bits.append("off")
        }
        return bits.joined(separator: " · ")
    }

    private func slotLine(_ s: LightSlot) -> String {
        var bits = ["\(s.from)–\(s.to)"]
        if let d = s.days, !d.isEmpty { bits.insert(d, at: 0) }
        if let p = s.power { bits.append(p) }
        if let sc = s.scene { bits.append(sc + (s.speed.map { " at \($0)" } ?? "")) }
        if let c = s.color { bits.append(c) }
        if let t = s.temp { bits.append("\(t)K") }
        if let d = s.dimming { bits.append("\(d)%") }
        return bits.joined(separator: " · ")
    }

    /// The bulb's dot: its colour when it is a #rrggbb, else yellow lit, grey off.
    private func swatch(_ b: LightBulb) -> Color {
        guard b.on == true, b.online != false else { return Color.secondary.opacity(0.4) }
        if let c = b.color, c.hasPrefix("#"), c.count == 7, let v = Int(c.dropFirst(), radix: 16) {
            return Color(red: Double(v >> 16 & 255) / 255, green: Double(v >> 8 & 255) / 255, blue: Double(v & 255) / 255)
        }
        return .yellow
    }

    // MARK: sending

    /// One switch: sent, then the page read again (the bulbs say what took);
    /// a refusal, or a bulb that did not answer, is the line at the top.
    private func send(_ set: @escaping @MainActor () async throws -> LightResults) {
        Task {
            do {
                let r = try await set()
                let bad = (r.results ?? []).filter { !$0.ok }
                failed = bad.isEmpty ? nil : bad.map { "\($0.name): \($0.error ?? "did not take")" }.joined(separator: "\n")
            } catch {
                failed = error.localizedDescription
            }
            await load.run { try await fetch() }
            dims = [:]
        }
    }
}
