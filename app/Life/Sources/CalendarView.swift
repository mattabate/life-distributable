import SwiftUI

/// One forward-looking agenda mixing the owner's own
/// dated steps, one-shot agent runs, reminders,
/// every session's standing check-ins and the scheduler's jobs, plus the
/// undated to-dos as "anytime" work. A dated step becomes an ask on the
/// board the day it is due and the hub nags until it is closed, so nothing
/// slips past.
struct CalendarView: View {
    @Environment(HubClient.self) private var hub
    @Environment(\.openURL) private var openURL
    @Environment(BoardStore.self) private var store
    @State private var cal = HubLoad<CalView>()
    /// Without the other device's build rows (the owner 2026-10-01: an install
    /// card appears only in the app it updates) — `CalView.forThisDevice`.
    private var view: CalView? { shown.view }
    @State private var memo = CalShown()
    /// `forThisDevice` and the day map, worked out once per load, never on
    /// each read: the body reads `view` a dozen times a pass.
    private var shown: CalShown { memo.update(cal) }
    /// The store's copy: RootView's one poll keeps it current.
    private var goals: [Goal] { store.goals }
    /// A failed move or close; the next good load clears it.
    @State private var actionError: String?
    private var error: String? { actionError ?? cal.error }
    @State private var selected: CalEntry?
    /// A `rec` row (a deferred rec on its review day) opens the rec's own page.
    /// A calendar id tapped in a card's text (Refs.swift) opens that item.
    @Environment(RefNav.self) private var nav
    @State private var showPast = false
    /// Closing one of the owner's own steps opens Respond: it closes with a
    /// message, never a bare swipe.
    @State private var respondTo: CalRespond?
    @State private var horizonDays = 60
    @State private var anytimeOpen = false
    @State private var expandedDays: Set<String> = []
    /// Day / Schedule, and only those two on the phone (wider views are too
    /// cramped); the tab lands on Schedule.
    /// Remembered so the tab comes back the way it was left, like the console.
    @AppStorage("cal.mode") private var modeRaw = CalMode.schedule.rawValue
    /// Which of the three lanes are switched off. An install from the
    /// six-calendar era has keys like "log"/"me"/"checkins" in here; none of
    /// them is a lane, so `CalFilters` drops them and every lane opens on
    /// rather than one staying invisible.
    @AppStorage("cal.off") private var offRaw = ""
    /// The day the grid is centred on once the owner moves off today; of the moment,
    /// so it is not persisted. nil = today. LIFE_CAL_DAY=YYYY-MM-DD opens a
    /// screenshot run on that day's week (ops/mac-screens.sh).
    @State private var picked: String? = ProcessInfo.processInfo.environment["LIFE_CAL_DAY"].flatMap { $0.isEmpty ? nil : $0 }
    /// TODAY IS THE HUB'S (cross-client audit 2026-09-27): the agenda's own
    /// `today`, computed once in the hub's zone, so the phone never rings a
    /// different day than the console. The device clock is only the first
    /// guess, before the first answer lands — a wrong guess reloads once.
    @State private var today = dayString(Date())
    private var anchor: String { picked ?? today }
    @State private var showFilters = false
    /// The phone's inbox, drawn in the page in place of the day (the tray
    /// icon becomes a calendar that goes back), grey edge to edge.
    @State private var inboxOpen = false
    /// The pile behind a collapsed box, listed in a sheet. A tapped row is held in `pendingOpen` until that sheet is
    /// gone, then opened — two sheets cannot swap in one breath.
    @State private var group: CalGroup?
    @State private var pendingOpen: CalEntry?
    /// A drop on a `run` row rewrites a whole cadence — it asks first.
    @State private var cadenceMove: CalCadenceMove?
    /// A drop on a repeating item asks: this one, or all future ones?
    @State private var repeatMove: CalRepeatMove?
    /// Counts the loads, so a late answer knows a newer one was asked for.
    @State private var loadGen = 0

    /// An install that last showed Week or Month has that word in its
    /// `@AppStorage` and there is no such mode any more, so it lands on
    /// Schedule — and `body` writes the migration back, or the mode picker
    /// would open with nothing selected.
    private var mode: CalMode { CalMode(rawValue: modeRaw) ?? .schedule }

    var body: some View {
        NavigationStack {
            Group {
                #if targetEnvironment(macCatalyst)
                macWeek.toolbar(.hidden, for: .navigationBar)
                #else
                phoneBody
                #endif
            }
            .task(id: modeRaw + anchor) { await load() }
            // Midnight turns the page: the hub's midnight, not the device's (a
            // phone in another time zone kept the hub's yesterday ringed). A
            // sleep to the next midnight in the hub's zone reloads, and the
            // load's answer moves today (and restarts this task); the device's
            // day-change notice asks the hub too, never guesses. A page left
            // open overnight kept yesterday's today until the next step or pull.
            .task(id: today) {
                while !Task.isCancelled {
                    var c = Calendar(identifier: .gregorian)
                    c.timeZone = Fmt.easternDay.timeZone
                    let next = c.date(byAdding: .day, value: 1, to: c.startOfDay(for: .now)) ?? .now.addingTimeInterval(3600)
                    try? await Task.sleep(for: .seconds(next.timeIntervalSinceNow + 5))
                    if Task.isCancelled { return }
                    await load()
                }
            }
            .onReceive(NotificationCenter.default.publisher(for: .NSCalendarDayChanged).receive(on: RunLoop.main)) { _ in Task { await load() } }
            #if !targetEnvironment(macCatalyst)
            // The desktop draws the panel inside the page (`macPanel`), never
            // as a sheet.
            .sheet(item: $selected, onDismiss: { Task { await load() } }) { e in CalEntrySheet(entry: e, goals: goals) }
            #endif
            .sheet(item: $respondTo) { r in RespondSheet(subject: r.entry.isTickBox ? RespondSubject(homework: r.entry, first: r.outcome) : RespondSubject(cal: r.entry, first: r.outcome), reload: { await load() }) }
            #if !targetEnvironment(macCatalyst)
            // The desktop draws the popout in the page too (`macPanel`).
            .sheet(item: $group, onDismiss: {
                if let e = pendingOpen { pendingOpen = nil; open(e) } else { Task { await load() } }
            }) { g in phoneGroupSheet(g) }
            #endif
            .sheet(isPresented: $showFilters) { CalFiltersSheet(filters: filtersBinding) }
            .onChange(of: nav.cal, initial: true) { _, e in if let e { nav.cal = nil; picked = e.day == today ? nil : e.day; open(e) } }
            .alert("Move every check-in?", isPresented: Binding(get: { cadenceMove != nil }, set: { if !$0 { cadenceMove = nil } })) {
                Button("Cancel", role: .cancel) { cadenceMove = nil }
                Button("Move them all") { if let m = cadenceMove { cadenceMove = nil; Task { await applyCadence(m) } } }
            } message: {
                Text(cadenceMove.map { "This is a standing check-in, not one event.\n\nMove EVERY check-in of “\($0.entry.title)” to \($0.cadence.replacingOccurrences(of: "@", with: " at "))?" } ?? "")
            }
            .confirmationDialog("This repeats", isPresented: Binding(get: { repeatMove != nil }, set: { if !$0 { repeatMove = nil } }), titleVisibility: .visible) {
                Button("Only this one") { if let m = repeatMove { repeatMove = nil; Task { await applyRepeat(m, scope: "one") } } }
                Button("This and all future ones") { if let m = repeatMove { repeatMove = nil; Task { await applyRepeat(m, scope: "future") } } }
                Button("Cancel", role: .cancel) { repeatMove = nil }
            } message: {
                Text(repeatMove.map { "“\($0.entry.title)” repeats \($0.entry.repeat ?? ""). Move it to \($0.at.isEmpty ? "the all-day band" : $0.at)?" } ?? "")
            }
        }
    }

    #if targetEnvironment(macCatalyst)
    /// The console's page: the rail down the left, the week beside it, the
    /// week's name between its own arrows (see CalendarWeek.swift).
    /// Laid out as `.cal-page` (the owner 2026-09-29: "I want the same exact
    /// layout within the desktop app"): the grey page, 10 above and 16 at the
    /// walls, the 226 rail and the grid 14 apart; the bar is ‹ borderless,
    /// the week's name at 20/600, › borderless, then a bordered Today.
    private var macWeek: some View {
        HStack(alignment: .top, spacing: 14) {
            CalRail(view: view, anchor: anchor, today: today, filters: filtersBinding,
                    onJump: { picked = $0 == today ? nil : $0 }, onOpen: { open($0) }, stamp: shown.stamp)
                .equatable()
                .frame(width: 226)
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 4) {
                    Button { step(-7) } label: { Text("‹") }
                        .buttonStyle(CalWebButtonStyle(kind: .icon)).help("Last week")
                    Text(calWeekLabel(calWeekStart(anchor)))
                        .font(.system(size: 20, weight: .semibold)).tracking(-0.2)
                        .padding(.horizontal, 2)
                    Button { step(7) } label: { Text("›") }
                        .buttonStyle(CalWebButtonStyle(kind: .icon)).help("Next week")
                    Button("Today") { picked = nil }
                        .buttonStyle(CalWebButtonStyle()).padding(.leading, 8)
                    Spacer()
                    if let error { ErrorBanner(message: error).fixedSize(horizontal: false, vertical: true) }
                }
                .padding(.bottom, 10)
                CalWeekGrid(start: calWeekStart(anchor), today: today, byDay: byDay, filters: filters,
                            onTap: { open($0) },
                            onTapGroup: { group = CalGroup(entries: $0) },
                            onMove: { e, day, at in Task { await move(e, day: day, at: at) } },
                            away: view?.away ?? [], stamp: shown.stamp)
                    .equatable()
            }
        }
        .padding(.horizontal, 16).padding(.top, 10)
        .background(Web.page)
        .overlay { macPanel }
    }

    /// The console's `.cal-overlay`: a dim ground over the PAGE with the
    /// panel near its top — under the top bar, never over it. It was a
    /// Catalyst sheet, which floats over the whole window and blocks it,
    /// top bar included: with the panel in the page the top bar stays a
    /// click away while a card is open. A click on the ground or Esc closes;
    /// the agenda reloads either way, as a sheet's onDismiss did.
    /// The "+N more" popout is drawn the same way: as a sheet it covered
    /// the top bar too.
    @ViewBuilder private var macPanel: some View {
        if let e = selected {
            panelGround(id: e.id) {
                CalEntrySheet(entry: e, goals: goals, close: { closePanel() })
            }
        } else if let g = group {
            panelGround(id: g.id) {
                macGroupPanel(g).frame(width: 420).frame(maxHeight: 560)
            }
        }
    }

    private func panelGround<ID: Hashable, P: View>(id: ID, @ViewBuilder _ panel: () -> P) -> some View {
        ZStack(alignment: .top) {
            Color.black.opacity(0.34)
                .contentShape(Rectangle())
                .onTapGesture { closePanel() }
            panel()
                .clipShape(RoundedRectangle(cornerRadius: 12))
                .overlay(RoundedRectangle(cornerRadius: 12).stroke(Web.line))
                .shadow(color: .black.opacity(0.3), radius: 20, y: 12)
                .padding(.top, 48)
        }
        .id(id)
        .transition(.opacity)
    }

    private func closePanel() {
        selected = nil
        group = nil
        Task { await load() }
    }
    #endif

    private var phoneBody: some View {
            VStack(spacing: 0) {
                if inboxOpen && mode == .day {
                    Text("Inbox").font(.title3.weight(.semibold))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal).padding(.bottom, 4)
                    inboxList
                } else {
                // The range lives in the page, not the navigation bar: the bar
                // gives a title about 90pt and clips "August 2026" to "ugust
                // 2026". Here it is always whole, and it is still the button
                // that opens the mode menu — Google Calendar's own title.
                Menu {
                    modeMenu
                } label: {
                    HStack(spacing: 4) {
                        Text(rangeLabel).font(.title3.weight(.semibold))
                        Image(systemName: "chevron.down").font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(.secondary)
                        Spacer()
                    }
                }
                .tint(.primary)
                .accessibilityIdentifier("cal-view")
                .padding(.horizontal).padding(.bottom, 4)
                if mode == .schedule { scheduleList } else { grid }
                }
            }
            // Open, the inbox is grey edge to edge, behind the status bar too.
            .background { if inboxOpen && mode == .day { Color(.systemGroupedBackground).ignoresSafeArea() } }
            .onChange(of: modeRaw) { _, _ in inboxOpen = false }
            .navigationTitle("")
            .navigationBarTitleDisplayMode(.inline)
            .askButton()
            .toolbar { toolbar }
            .onAppear {
                // ops/screens.sh calendar:day — the mode a screenshot opens on.
                if let m = ProcessInfo.processInfo.environment["LIFE_CAL_MODE"], CalMode(rawValue: m) != nil { modeRaw = m }
                // calendar:inbox is Day with the inbox open, after the mode change has closed it.
                if ProcessInfo.processInfo.environment["LIFE_CAL_MODE"] == "inbox" {
                    modeRaw = CalMode.day.rawValue
                    DispatchQueue.main.async { inboxOpen = true }
                }
                if CalMode(rawValue: modeRaw) == nil { modeRaw = CalMode.schedule.rawValue }
            }
    }

    // MARK: chrome

    private var rangeLabel: String {
        switch mode {
        case .schedule: return "Calendar"
        case .day: return parseDay(anchor)?.formatted(.dateTime.weekday(.wide).month(.abbreviated).day()) ?? anchor
        }
    }

    /// The menu behind the title. No "Today" button in it, and
    /// it is not a loss — the tab opens on Schedule, which always starts at
    /// today, and Day opens on today until the arrows move it.
    @ViewBuilder private var modeMenu: some View {
        Picker("Mode", selection: $modeRaw) {
            ForEach(CalMode.allCases) { m in Label(m.label, systemImage: m.icon).tag(m.rawValue) }
        }.pickerStyle(.inline)
        // Reducing to "what do I have to do today" is a toggle in the menu
        // itself, not three taps into a sheet. Lit, only the red rows are left.
        Toggle(isOn: Binding(get: { filters.mineOnly }, set: { on in
            var f = filters; f.mineOnly = on; filtersBinding.wrappedValue = f
        })) { Label("Just mine", systemImage: "person.fill") }
        Button { showFilters = true } label: { Label("Show…", systemImage: "line.3.horizontal.decrease.circle") }
    }

    @ToolbarContentBuilder private var toolbar: some ToolbarContent {
        // No leading item: the title below the bar IS the mode menu, so an
        // icon up here would be the same menu twice.
        ToolbarItemGroup(placement: .topBarTrailing) {
            if mode == .day {
                if !inboxOpen {
                Button { step(-1) } label: { Image(systemName: "chevron.left") }
                    .accessibilityLabel("Back").accessibilityIdentifier("cal-prev")
                Button { step(1) } label: { Image(systemName: "chevron.right") }
                    .accessibilityLabel("Forward").accessibilityIdentifier("cal-next")
                }
                // The anytime tasks: the grid has no cell for a row with no date, so they live one tap
                // away, with the overdue rows that are past their cell. The
                // button is a toggle: open, it is a calendar that goes back.
                Button { inboxOpen.toggle() } label: {
                    Image(systemName: inboxOpen ? "calendar" : "tray").overlay(alignment: .topTrailing) {
                        if !inboxOpen && anytimeCount > 0 {
                            Circle().fill(.red).frame(width: 7, height: 7).offset(x: 4, y: -3)
                        }
                    }
                }
                .accessibilityLabel(inboxOpen ? "Day" : "Inbox").accessibilityIdentifier("cal-anytime")
            } else {
                Picker("Range", selection: $showPast) { Text("Upcoming").tag(false); Text("Past").tag(true) }
                    .pickerStyle(.segmented).frame(width: 170)
                    .onChange(of: showPast) { _, _ in Task { await load() } }
            }
        }
    }

    private func step(_ n: Int) {
        #if targetEnvironment(macCatalyst)
        let to = calAddDays(anchor, n)
        picked = to == today ? nil : to
        return
        #endif
        switch mode {
        // Back on today is nil, as on the desktop: a picked today stayed
        // yesterday's page past midnight.
        case .day:
            let to = calAddDays(anchor, n)
            picked = to == today ? nil : to
        case .schedule: break
        }
    }

    private var visibleRange: (String, String) {
        #if targetEnvironment(macCatalyst)
        // The week AND the rail's mini month, in one fetch (`calFetchRange`).
        let w = calWeekStart(anchor), m = calMonthGridStart(anchor)
        return (min(w, m), max(calAddDays(w, 6), calAddDays(m, 41)))
        #endif
        switch mode {
        case .day: return (anchor, anchor)
        case .schedule:
            let t = today
            return showPast ? (calAddDays(t, -30), calAddDays(t, -1)) : (t, calAddDays(t, horizonDays))
        }
    }

    private var filters: CalFilters {
        let keys = Set(CalCals.all.map(\.key))
        return CalFilters(off: Set(offRaw.split(separator: ",").map(String.init)).intersection(keys))
    }
    private var filtersBinding: Binding<CalFilters> {
        Binding(get: { filters }, set: { f in
            offRaw = f.off.sorted().joined(separator: ",")
        })
    }

    // MARK: the grid modes

    /// Only `days` feeds the grid — an overdue or undated row has no cell to
    /// sit in and belongs in the tray, exactly as it does in the console rail.
    private var byDay: [String: [CalEntry]] { shown.byDay }
    private var anytimeCount: Int {
        ((view?.anytime ?? []).filter { $0.item == true } + (view?.overdue ?? []) + (view?.due ?? []) + (view?.soon ?? [])).filter { filters.shows($0) }.count
    }

    @ViewBuilder private var grid: some View {
        VStack(spacing: 0) {
            if let error { ErrorBanner(message: error).padding(.horizontal) }
            if view == nil && error == nil {
                Spacer(); ProgressView(); Spacer()
            } else {
                CalTimeGrid(day: anchor, today: today,
                            entries: byDay[anchor] ?? [], filters: filters,
                            onTap: { open($0) },
                            onTapGroup: { group = CalGroup(entries: $0) },
                            onMove: { e, at in Task { await move(e, day: anchor, at: at) } },
                            away: view?.away(on: anchor) ?? [])
                    .id(anchor)   // a new day redraws, but a reload keeps the scroll
            }
        }
    }

    /// The inbox behind the tray: what the owner still owes. Overdue first
    /// (missed steps stack up here), and the rows stay in their own day cells
    /// too — this is a tray over the calendar, not a move. The heading says
    /// "Overdue", as the console rail does, and each row wears the day it
    /// slipped from.
    private var inboxList: some View {
            List {
                let overdue = (view?.overdue ?? []).filter { filters.shows($0) }
                if !overdue.isEmpty {
                    Section {
                        ForEach(overdue) { row($0, day: $0.day, dated: true) }
                    } header: {
                        HStack { Text("Overdue").foregroundStyle(.red); Spacer(); Text("\(overdue.count)") }
                    }
                }
                // Due: today's steps, and a weekly homework all week before
                // its day — the console rail's list, each row wearing its day.
                let due = (view?.due ?? []).filter { filters.shows($0) }
                if !due.isEmpty {
                    Section {
                        ForEach(due) { row($0, day: $0.day, dated: true) }
                    } header: {
                        HStack { Text("Due"); Spacer(); Text("\(due.count)") }
                    }
                }
                // Do soon: the owner's steps due on a later day, each
                // wearing its day.
                let soon = (view?.soon ?? []).filter { filters.shows($0) }
                if !soon.isEmpty {
                    Section {
                        ForEach(soon) { row($0, day: $0.day, dated: true) }
                    } header: {
                        HStack { Text("Do soon"); Spacer(); Text("\(soon.count)") }
                    }
                }
                // Anytime = the owner's undated to-dos (calendar items). The
                // open asks a live session is blocked on are not listed:
                // immediate things, on the Sessions list (2026-12-11).
                let anytime = (view?.anytime ?? []).filter { filters.shows($0) && $0.item == true }
                if !anytime.isEmpty || (overdue.isEmpty && due.isEmpty && soon.isEmpty) {
                    Section {
                        if anytime.isEmpty {
                            Text("Nothing owed.").foregroundStyle(.secondary)
                        }
                        ForEach(anytime) { row($0, day: "") }
                    } header: { Text("Anytime") }
                }
            }
            .listStyle(.insetGrouped)
    }

    /// The popout behind a collapsed box: every member on its own line, in the
    /// order the box holds them (time order), each row opening its full card.
    #if targetEnvironment(macCatalyst)
    /// The console's popout (`calGroupPanelHTML`, the owner 2026-09-29: the web's
    /// layout): the lane's swatch, the long day at 600 and "N recurring runs
    /// in one box" / "7 steps in <session>" grey, ✕; then one rail line per
    /// member — dot, time, ○ ✓ ✕ and the title — each opening its own panel.
    private func macGroupPanel(_ g: CalGroup) -> some View {
        let es = g.entries
        let lane = es.first.map(CalCals.of) ?? CalCals.agents
        let name = calGroupLabel(es)
        let what = es.allSatisfy({ calMinutes($0.at) == nil }) ? "\(es.count) all day"
            : name.badge.hasPrefix("+") ? "\(es.count) \(lane.label.lowercased()) in one box" : "\(name.badge) in \(name.title)"
        let panel = VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 10) {
                    RoundedRectangle(cornerRadius: 3).fill(lane.color).frame(width: 12, height: 12)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(parseDay(es.first?.day ?? "")?.formatted(.dateTime.weekday(.wide).month(.wide).day().year()) ?? "")
                            .font(.system(size: 14, weight: .semibold))
                        Text(what).font(.system(size: 12.5)).foregroundStyle(Web.muted)
                    }
                    Spacer()
                    Button { closePanel() } label: { Text("✕").font(.system(size: 15)) }
                        .buttonStyle(CalWebButtonStyle()).help("Close").keyboardShortcut(.cancelAction)
                }
                .padding(.vertical, 12).padding(.horizontal, 14)
                Web.line.frame(height: 1)
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(es) { e in
                        Button { group = nil; open(e) } label: {
                            HStack(spacing: 5) {
                                Circle().fill(CalCals.shade(e)).frame(width: 7, height: 7)
                                Text(e.at ?? "").monospacedDigit().opacity(0.7)
                                Text(calGlyph(e) + e.label).strikethrough(calStruck(e)).lineLimit(1)
                                Spacer(minLength: 0)
                            }
                            .font(.system(size: 12.5)).foregroundStyle(.primary)
                            .opacity(CalCals.isClosed(e) ? 0.5 : 1)
                            .padding(.vertical, 2)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 14).padding(.vertical, 8)
            }
        // As tall as its rows; a pile past the panel's 560 scrolls.
        return ViewThatFits(in: .vertical) { panel; ScrollView { panel } }
            .background(Web.panel)
    }
    #endif

    private func phoneGroupSheet(_ g: CalGroup) -> some View {
        NavigationStack {
            List {
                Section {
                    ForEach(g.entries) { e in
                        Button { pendingOpen = e; group = nil } label: { CalEntryRow(entry: e, goals: goals) }
                            .buttonStyle(.plain)
                    }
                }
            }
            // A run of record is named for its session — "7 steps in Migrate
            // the movie site": the deliverable, then the steps that made it.
            .navigationTitle(g.title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Close") { group = nil } } }
        }
        .presentationDetents([.medium, .large])
    }

    /// Every row, a rec's too, pops out as the card in the calendar; a rec's
    /// card carries "open rec" to the Recs tab.
    private func open(_ e: CalEntry) { selected = e }

    /// A drop: an item takes the new day/time; a repeating item asks one-or-
    /// all-future first; a check-in's drop is a cadence rewrite and asks first.
    private func move(_ e: CalEntry, day: String, at: String) async {
        switch calMovable(e) {
        case .item:
            if !(e.repeat ?? "").isEmpty { repeatMove = CalRepeatMove(entry: e, day: day, at: at); return }
            do { _ = try await hub.patchCalItem(e.id, ["day": day, "at": at]); await load() }
            catch { actionError = error.localizedDescription }
        case .run:
            let cad = calNewCadence(e.repeat ?? "", day: day, at: at)
            if cad.isEmpty { actionError = "A check-in needs a time — drop it on the grid, not the all-day band."; return }
            cadenceMove = CalCadenceMove(entry: e, cadence: cad)
        case .none:
            actionError = calWhyStuck(e)
        }
    }

    private func applyCadence(_ m: CalCadenceMove) async {
        guard let t = m.entry.thread_id else { return }
        do { _ = try await hub.patchThread(t, ["schedule": m.cadence]); await load() }
        catch { actionError = error.localizedDescription }
    }

    private func applyRepeat(_ m: CalRepeatMove, scope: String) async {
        do { _ = try await hub.patchCalItem(m.entry.id, ["day": m.day, "at": m.at, "scope": scope]); await load() }
        catch { actionError = error.localizedDescription }
    }

    // MARK: Schedule — the agenda, exactly as it was

    private var scheduleList: some View {
            List {
                if let error { Section { ErrorBanner(message: error) } }
                if let v = view {
                    // Schedule is the mode the tab opens on, so "Just mine"
                    // and the lane switches have to reach it too — a toggle
                    // that changes Day and not Schedule is a lie (the console
                    // rail has always filtered all four of its modes).
                    // Under Past the days themselves are drawn, and an overdue
                    // row lives on one of them — listing the tray as well would
                    // print it twice on one screen.
                    let overdue = showPast ? [] : v.overdue.filter { filters.shows($0) }
                    let due = showPast ? [] : (v.due ?? []).filter { filters.shows($0) }
                    // Nor what is still ahead: Past is the days alone.
                    let anytime = showPast ? [] : v.anytime.filter { filters.shows($0) && $0.item == true }
                    let soon = showPast ? [] : (v.soon ?? []).filter { filters.shows($0) }
                    if !overdue.isEmpty {
                        Section {
                            ForEach(overdue) { row($0, day: $0.day, dated: true) }
                        } header: {
                            HStack { Text("Overdue").foregroundStyle(.red); Spacer(); Text("\(overdue.count)") }
                        }
                    }
                    // Due: what the owner owes that has not slipped — today's
                    // steps, and a weekly homework all week before its day.
                    // The console rail's list, each row wearing its day.
                    if !due.isEmpty {
                        Section {
                            ForEach(due) { row($0, day: $0.day, dated: true) }
                        } header: {
                            HStack { Text("Due"); Spacer(); Text("\(due.count)") }
                        }
                    }
                    // Do soon: the owner's steps on a later day, the console's order
                    // (Overdue, Due, Do soon, Anytime, the days).
                    if !soon.isEmpty {
                        Section {
                            ForEach(soon) { row($0, day: $0.day, dated: true) }
                        } header: {
                            HStack { Text("Do soon"); Spacer(); Text("\(soon.count)") }
                        }
                    }
                    if !anytime.isEmpty {
                        Section {
                            DisclosureGroup(isExpanded: $anytimeOpen) {
                                ForEach(anytime) { row($0, day: "") }
                            } label: {
                                HStack {
                                    Label("Anytime", systemImage: "tray").font(.body.weight(.medium))
                                    Spacer()
                                    Text("\(anytime.count)").foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                    ForEach(visibleDays(v)) { d in
                        // The owner's items first; the standing check-ins/jobs
                        // of the day fold into one row so they never drown
                        // the thing they have to do. Decided actions (the
                        // agenda carries every action on its decided day)
                        // fold the same way; a still-proposed one is waiting
                        // on the owner and keeps its own row. So does their
                        // own record: what they read, decided and did that
                        // day is the point of the day; only the agents'
                        // trail folds.
                        let routine = d.entries.filter { $0.kind == "run" || $0.kind == "job" }
                        let decided = d.entries.filter { $0.did == true ? CalCals.of($0).key == "agents" : ($0.kind == "action" && $0.state != "proposed") }
                        // A repeat's later occurrences (hub `coming`, 10-05) fold
                        // the same way: three daily practices on each of sixty
                        // days would bury the one row that is the owner's this week.
                        let coming = d.entries.filter { $0.coming == true }
                        let primary = d.entries.filter { !routine.contains($0) && !decided.contains($0) && $0.coming != true }
                        Section {
                            ForEach(v.away(on: d.day)) { a in
                                CalAwayBar(span: a)
                            }
                            if d.entries.isEmpty && v.away(on: d.day).isEmpty { Text("Nothing scheduled").foregroundStyle(.tertiary) }
                            ForEach(primary) { row($0, day: d.day) }
                            if !coming.isEmpty {
                                foldedRows(coming, day: d.day, key: d.day + "/coming", icon: "repeat",
                                           label: coming.count == 1 ? "1 repeat" : "\(coming.count) repeats",
                                           sub: coming.map { $0.title }.joined(separator: " · "))
                            }
                            if !routine.isEmpty {
                                foldedRows(routine, day: d.day, key: d.day, icon: "clock.arrow.circlepath",
                                           label: routine.count == 1 ? "1 agent check-in" : "\(routine.count) agent check-ins",
                                           sub: routine.map { ($0.at ?? "") + " " + $0.title }.joined(separator: " · "))
                            }
                            if !decided.isEmpty {
                                foldedRows(decided, day: d.day, key: d.day + "/actions", icon: CalKind.icon("action"),
                                           label: decided.count == 1 ? "1 agent action" : "\(decided.count) agent actions",
                                           sub: decided.map { $0.verb == nil ? $0.state + " · " + $0.title : $0.label }.joined(separator: " · "))
                            }
                        } header: { dayHeader(d.day, today: v.today) }
                    }
                    if !showPast {
                        Section {
                            Button("Show \(horizonDays + 60) days") { horizonDays += 60; Task { await load() } }
                        }
                    }
                } else if error == nil {
                    ProgressView()
                }
            }
            // No "+": every dated thing is put here by a session (`lifectl cal
            // add`); items are never added by hand.
            .refreshable { await load() }
    }

    /// One summary row per day for the rows that are not the owner's to do, opening
    /// into the list (the check-ins, the decided actions).
    private func foldedRows(_ rows: [CalEntry], day: String, key: String, icon: String, label: String, sub: String) -> some View {
        DisclosureGroup(isExpanded: Binding(get: { expandedDays.contains(key) }, set: { if $0 { expandedDays.insert(key) } else { expandedDays.remove(key) } })) {
            ForEach(rows) { row($0, day: day) }
        } label: {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Image(systemName: icon).foregroundStyle(CalCals.agents.color).frame(width: 22)
                VStack(alignment: .leading, spacing: 2) {
                    Text(label).font(.subheadline)
                    Text(sub).font(.caption2).foregroundStyle(.tertiary).lineLimit(1)
                }
            }
        }
    }

    /// Closed is a look, never a filter: a done row is ✓, a dismissed one ✕
    /// and struck, and both stay on their day — as on the console's Schedule.
    /// Upcoming drops the empty days except today.
    private func visibleDays(_ v: CalView) -> [CalDay] {
        let f = filters
        // An open to-do is listed once, under Do soon — not again on the day
        // it was added (the Day grid does draw it there).
        var days = v.days.map { CalDay(day: $0.day, entries: $0.entries.filter { f.shows($0) && !($0.soon == true && !CalCals.isClosed($0)) }) }
        if !showPast {
            days = days.filter { !$0.entries.isEmpty || $0.day == v.today || !v.away(on: $0.day).isEmpty }
        }
        if !showPast, !days.contains(where: { $0.day == v.today }) {
            days.insert(CalDay(day: v.today, entries: []), at: 0)
            days.sort { $0.day < $1.day }
        }
        return days
    }

    @ViewBuilder private func dayHeader(_ day: String, today: String) -> some View {
        let d = parseDay(day)
        let label: String = {
            guard let d else { return day }
            if day == today { return "Today · " + d.formatted(.dateTime.weekday(.wide).month(.abbreviated).day()) }
            if let t = parseDay(today), Calendar.current.date(byAdding: .day, value: 1, to: t).map({ dayString($0) }) == day {
                return "Tomorrow · " + d.formatted(.dateTime.weekday(.wide).month(.abbreviated).day())
            }
            return d.formatted(.dateTime.weekday(.wide).month(.abbreviated).day())
        }()
        Text(label).foregroundStyle(day == today ? Color.accentColor : .secondary)
    }

    /// `dated`: the row is drawn away from its day (the Overdue pile), so it
    /// says the day too.
    private func row(_ e: CalEntry, day: String, dated: Bool = false) -> some View {
        Button {
            // Every row opens the entry sheet; a rec's has "open rec" (`open`).
            open(e)
        } label: {
            CalEntryRow(entry: e, goals: goals, dated: dated)
        }
        .buttonStyle(.plain)
        .chatAbout(ChatSubject(
            screen: "Calendar",
            title: e.title,
            facts: calChatFacts(e, day: day),
            code: "app/Life/Sources/CalendarView.swift (CalEntryRow) ← hub GET /api/v1/calendar"))
        .swipeActions(edge: .trailing) { swipes(e) }
    }

    /// Done / Dismiss / Reopen on a swipe (items and asks only).
    @ViewBuilder private func swipes(_ e: CalEntry) -> some View {
            if e.isOpen && e.isOwnerStep {
                // The owner's own step closes with words: the swipe opens Respond
                // with that chip lit, and Send waits for the note.
                Button { respondTo = CalRespond(entry: e, outcome: "done") } label: { Label(e.outcomeLabel("done") ?? "Done", systemImage: "checkmark") }.tint(.green)
                Button { respondTo = CalRespond(entry: e, outcome: "wont") } label: { Label(e.outcomeLabel("wont") ?? "Won't do", systemImage: "xmark") }.tint(.gray)
            } else if e.isOpen && e.isInstall {
                // An app build is installed, not "done": the same
                // tap dance as the chat card — open the manifest, quit after
                // the prompt, close by "app" (the hub reopens it if the phone
                // never reports the build). No link → the sheet's Respond.
                if let u = e.installLink {
                    Button { install(e, u) } label: { Label("Install", systemImage: "square.and.arrow.down") }.tint(CalCals.install)
                }
                Button { Task { await resolve(e, "dismissed") } } label: { Label("Won't install", systemImage: "xmark") }.tint(.gray)
            } else if e.isOpen && (e.isItem || e.ask_id != nil) {
                // Homework is a tick: the hub's Did it / Skip, nothing to say;
                // a reminder (no outcomes) is Read; any other open row, Done / Dismiss.
                Button { Task { await resolve(e, "done") } } label: { Label(e.outcomeLabel("done") ?? (e.isNote ? "Read" : "Done"), systemImage: "checkmark") }.tint(.green)
                // A bare dismissal wakes nobody, so it never wears "Won't do",
                // the button that sends words; Skip and Drop keep theirs.
                Button { Task { await resolve(e, "dismissed") } } label: { Label(e.outcomeLabel("wont").flatMap { $0 == "Won't do" ? nil : $0 } ?? "Dismiss", systemImage: "xmark") }.tint(.gray)
            } else if e.isItem && e.isClosed {
                // Closed by mistake → flip it back. Reopen alone, as on the
                // console: a closed step of the owner's re-closes with words, never a bare Dismiss.
                Button { Task { await resolve(e, "scheduled") } } label: { Label("Reopen", systemImage: "arrow.uturn.backward") }.tint(.orange)
            }
    }

    private func resolve(_ e: CalEntry, _ state: String) async {
        do {
            if e.isItem { _ = try await hub.resolveCalItem(e.id, state: state) }
            else if let a = e.ask_id { _ = try await hub.resolveAsk(a, state: state) }
            await load()
        } catch { actionError = error.localizedDescription }
    }

    /// The install tap, as `AskCard.linkButton` does it: open the manifest,
    /// hand the self-restart to InstallState, close the ask by "app" so the
    /// row leaves at once — and the record row lands at this minute.
    private func install(_ e: CalEntry, _ u: URL) {
        openURL(u)
        AppDelegate.push.install.tapped(e.title)
        Task {
            if let a = e.ask_id { _ = try? await hub.resolveAsk(a, state: "done", note: "tapped Install", by: "app") }
            await load()
        }
    }

    /// Through `cal` (HubLoad), not `.hubTask`: the range follows the mode
    /// and anchor, and only the Schedule list pulls to refresh.
    private func load() async {
        // One fetch covers the mode's range plus a week either side, so a
        // step to the next week draws from what is already here.
        let (a, b) = visibleRange
        #if targetEnvironment(macCatalyst)
        let pad = 0
        #else
        let pad = mode == .schedule ? 0 : 7
        #endif
        // Goals and the tab's oval come from the store: a change here bumps
        // the hub's change feed and RootView's poll refreshes both, so a
        // board, threads and goals refetch on every step was three wasted calls.
        // The newest load wins: a slow answer for a range already left (Past
        // then Upcoming, a reload after a move) is dropped as a cancelled one
        // is, never written over the newer.
        loadGen += 1
        let gen = loadGen
        await cal.run {
            let v = try await hub.calendar(from: calAddDays(a, -pad), to: calAddDays(b, pad))
            if gen != loadGen { throw CancellationError() }
            return v
        }
        if gen != loadGen { return }
        if cal.error == nil { actionError = nil }
        // The hub's today decides; a wrong guess moves the range (and the
        // task id), which fetches again.
        if let t = view?.today, t != today { today = t }
    }
}

/// One load's agenda as the page draws it, recomputed only when `HubLoad`'s
/// stamp moves. Its `stamp` is what the rail and the week compare (their
/// `==`): every refresh of the store redrew the page (the root's openURL
/// was a new closure each pass), and SwiftUI compared every entry of the
/// month field by field to find nothing changed, a second of a stuck main
/// thread per pass in a debug build, clicks on the top bar lost in it.
@MainActor final class CalShown {
    private(set) var stamp = -1
    private(set) var view: CalView?
    private(set) var byDay: [String: [CalEntry]] = [:]

    func update(_ cal: HubLoad<CalView>) -> CalShown {
        if stamp != cal.stamp {
            view = cal.value?.forThisDevice
            var m: [String: [CalEntry]] = [:]
            for d in view?.days ?? [] { m[d.day] = d.entries }
            byDay = m
            stamp = cal.stamp
        }
        return self
    }
}

/// The members of a collapsed box, on their way to the popout sheet.
struct CalGroup: Identifiable {
    let entries: [CalEntry]
    var id: String { entries.map(\.id).joined(separator: ",") }
    var title: String {
        let name = calGroupLabel(entries)
        return name.badge.hasPrefix("+") ? "\(entries.count) at \(entries.first?.at ?? "")" : "\(name.badge) in \(name.title)"
    }
}

/// A check-in dropped somewhere new: the whole cadence, waiting on an OK.
struct CalCadenceMove: Identifiable {
    let entry: CalEntry
    let cadence: String
    var id: String { entry.id + ":" + cadence }
}

/// A repeating item dropped somewhere new: one occurrence or the whole
/// chain? Google's question, waiting on an answer.
struct CalRepeatMove: Identifiable {
    let entry: CalEntry
    let day: String
    let at: String
    var id: String { entry.id + ":" + day + ":" + at }
}

/// An owner's step with the chip they chose, on its way to the Respond sheet.
struct CalRespond: Identifiable {
    let entry: CalEntry
    let outcome: String
    var id: String { entry.id + ":" + outcome }
}

extension CalEntry {
    /// One of the owner's own tasks (the hub's kind `owner`, a real item): the
    /// only rows that close with words rather than a tap.
    var isOwnerStep: Bool { isItem && kind == "owner" && !isHomework }
    /// A to-do no session is behind (soon, no thread): the owner's words close
    /// it on the hub and nothing is woken to hear them. `calLoneTodo` on the
    /// console.
    var isLoneTodo: Bool { soon == true && (thread_id ?? "").isEmpty }
    /// Homework is a COMPLETION, not a conversation: one tick, no words — and
    /// the hub ticks it itself when the evidence lands. A chore no session is
    /// behind closes the same way: the hub's `tick`.
    var isHomework: Bool { isItem && (tick == true || kind == "homework") }
    /// A reminder (`note`): a date to remember, nothing to do. One of My
    /// tasks, drawn like every other row, answering in the homework box with
    /// NO chips: Send empty = read, Send with words = the response
    /// (RespondSubject(homework:)).
    var isNote: Bool { isItem && kind == "note" }
    /// Answers with a tick box (Did it · Skip · Send; a reminder's bare Send),
    /// not a step's words.
    var isTickBox: Bool { isHomework || isNote }
    /// The hub's word for one of the row's answers (`outcomes`), nil when it
    /// sent none for that value.
    func outcomeLabel(_ value: String) -> String? { outcomes?.first { $0.value == value }?.label }
}

/// Kind → icon and label. The COLOUR is not here: it is the row's lane
/// (`CalCals.of`), because a proposed action is red and a decided one is grey,
/// which the kind alone cannot say.
enum CalKind {
    static func icon(_ k: String) -> String {
        switch k {
        // An open owner's step is a hollow circle — the ○ of "still to do"
        // (calGlyph), Reminders' own mark — not a hand: the row must read as
        // unfinished until the owner closes it.
        case "owner": "circle"
        // Homework is the owner's too — the same hollow ○ until they (or a finished
        // round) closes it; the light-blue lane says which kind of step it is.
        case "homework": "circle"
        case "agent": "sparkles"
        case "note": "bell.fill"
        case "run": "clock.arrow.circlepath"
        case "job": "gearshape.2"
        case "ask": "exclamationmark.bubble"
        case "action": "checkmark.shield"
        case "rec": "lightbulb"
        default: "circle"
        }
    }
    /// The row's icon, with the one ask kind that is its own cell: an app
    /// build wears the chat card's download arrow.
    static func icon(_ e: CalEntry) -> String { e.isInstall ? "square.and.arrow.down" : icon(e.kind) }
    /// The kind's word is the hub's `kind_label` — the console's pill says the same.
    static func label(_ e: CalEntry) -> String { e.kind_label ?? e.kind }
}

struct CalEntryRow: View {
    let entry: CalEntry
    let goals: [Goal]
    /// Drawn away from its day (the Overdue pile): the meta line says
    /// "Tue 16 20:00" instead of the bare minute — `calWhenShort`, the same
    /// words the console rail prints.
    var dated = false
    var body: some View {
        // The grid's one closed rule (Models.isClosed plus an accepted rec's
        // filed bar, a decided action, and won't-do) — the list and the grid
        // must fade the same rows.
        let closed = CalCals.isClosed(entry)
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: closed ? (calStruck(entry) ? "xmark.circle" : "checkmark.circle.fill") : CalKind.icon(entry))
                .foregroundStyle(closed ? Color.secondary : CalCals.shade(entry))
                .frame(width: 22)
                .padding(.top, 2)
            VStack(alignment: .leading, spacing: 3) {
                // A deferred rec on its review day reads as the question it
                // is: "Check back: <title>"; a record reads as its
                // deed: "Read: <title>", "Approved: <title>". The
                // strike is won't-do's alone (✓ + strikethrough reads as its
                // own opposite — see calGlyph); a
                // done row keeps its ✓ icon and fades, unstruck.
                Text(md(entry.verb == nil && entry.kind == "rec" ? "Check back: " + entry.title : entry.label))
                    .font(.body.weight(calIsOwner(entry) && !closed ? .semibold : .regular))
                    .strikethrough(calStruck(entry))
                    .foregroundStyle(closed ? .secondary : .primary)
                    .multilineTextAlignment(.leading)
                if let d = entry.detailShown, !d.isEmpty, entry.kind != "run", entry.kind != "job" {
                    Text(md(d)).font(.caption).foregroundStyle(.secondary).lineLimit(2).multilineTextAlignment(.leading)
                }
                // A row of tags wraps whole tags to a new line; an HStack
                // squeezed each tag until it broke mid-word.
                FlowRow(spacing: 6) {
                    // An open to-do never says a time as if it were due then.
                    if entry.soon == true && !closed { Text(calAdded(entry)) }
                    else if dated { Text(calWhenShort(entry)) }
                    else if let at = entry.at, !at.isEmpty { Text(at) }
                    Text(CalKind.label(entry))
                    if let r = entry.repeat, !r.isEmpty { Text(entry.kind == "run" || entry.kind == "job" ? scheduleLabel(r) : r) }
                    if entry.overdue == true { Text("overdue").foregroundStyle(.red) }
                    if entry.state == "fired" { Text("on your board") }
                    // The row's session, live: the board's own pills, so the
                    // step just answered says its session is on it.
                    // Nothing on a quiet session.
                    ForEach(Array((entry.live ?? []).enumerated()), id: \.offset) { _, p in PillChip(pill: p) }
                    // A record says whose hands and which session — "by
                    // <actor> · <session>", the portfolio line under the
                    // deed; an action's row says what became of it and who decided.
                    if entry.did == true {
                        if let a = entry.actor { Text("by \(a)") }
                        if let t = entry.thread_title, !t.isEmpty { Text(t).lineLimit(1) }
                    } else if entry.kind == "action" { Text(entry.state + (entry.actor.map { " by \($0)" } ?? "")) }
                    if let g = entry.goal_id, let t = goals.first(where: { $0.id == g })?.title { Text("◎ \(t)") }
                }.font(.caption2).foregroundStyle(.tertiary)
            }
            Spacer(minLength: 0)
        }
        .contentShape(Rectangle())
    }
}

/// Detail sheet: full text, Done/Dismiss for items and asks, open the session.
/// What a chat about a row is told (its own function: inline, the array
/// outgrew the type-checker) — the held-down row.
func calChatFacts(_ e: CalEntry, day: String) -> String {
    let at: String = e.at.map { $0.isEmpty ? "" : " at \($0)" } ?? ""
    let when: String = e.soon == true && e.isOpen
        ? "no due day (an anytime to-do), \(calAdded(e))"
        : (day.isEmpty ? "no date (anytime)" : day) + at + (e.overdue == true ? " — OVERDUE" : "")
    var lines: [String] = [
        "- `\(e.id)`, kind \(e.kind) (\(CalKind.label(e))), state \(e.state)",
        "- " + when,
    ]
    if let r = e.repeat, !r.isEmpty { lines.append("- repeats \(r)") }
    if let g = e.goal_id { lines.append("- goal: \(g)") }
    if let t = e.thread_id { lines.append("- session: `\(t)`") }
    if let a = e.ask_id { lines.append("- ask: `\(a)`") }
    if let a = e.actor { lines.append("- by: \(a)") }
    if e.did == true { lines.append("- a record: \(e.verb ?? "did") at that minute" + (e.thread_title.map { ", a step of “\($0)”" } ?? "")) }
    if let r = e.ref { lines.append("- ref: `\(r)`") }
    if let d = e.detail, !d.isEmpty { lines.append("- detail:\n\(d.prefix(1000))") }
    return lines.joined(separator: "\n")
}

struct CalEntrySheet: View {
    @Environment(HubClient.self) private var hub
    @Environment(\.dismiss) private var dismiss
    let entry: CalEntry
    let goals: [Goal]
    @State private var thread: Thread?
    @State private var error: String?
    /// A proposed action's row carries its approval card (the
    /// calendar decides, not just lists) — fetched by `ref`, drawn like the
    /// board's card, and deciding it closes the sheet (the agenda reloads).
    @State private var action: Action?
    /// An open install row carries the chat's own install cell, not a Done
    /// button: the ask itself, fetched by id, drawn as
    /// `AskCard(.inline)` — title, description, one teal Install button, the
    /// same tap dance and self-restart. Installing closes this sheet.
    @State private var ask: Ask?
    /// The owner's step or homework, still open: the answer drawn on this page.
    @State private var respond: RespondModel?
    private var isProposedAction: Bool { entry.refKind == "action" && entry.state == "proposed" }

    /// The desktop's panel is an overlay in the page, not a presentation, so
    /// `dismiss` is nothing there: the page hands over its own close.
    var close: (() -> Void)? = nil
    /// Close the panel, whichever way it was opened.
    private func shut() { if let close { close() } else { dismiss() } }

    init(entry: CalEntry, goals: [Goal], close: (() -> Void)? = nil) {
        self.entry = entry
        self.goals = goals
        self.close = close
        let subject: RespondSubject? = !entry.isOpen ? nil
            : entry.isTickBox ? RespondSubject(homework: entry, first: "")
            : entry.isOwnerStep ? RespondSubject(cal: entry, first: "") : nil
        _respond = State(initialValue: subject.map { RespondModel($0) })
    }
    private var isOpenInstall: Bool { entry.isInstall && entry.isOpen && entry.ask_id != nil }
    /// An open ask's Respond: the chat bar replying to it, words alone.
    private var askArm: ArmedReply? {
        guard !entry.isItem, entry.isOpen, let id = entry.ask_id else { return nil }
        return ArmedReply(kind: .ask, id: id, title: entry.title, outcome: "")
    }
    /// The card the session opens on: a proposal's row lands on the proposal
    /// (the audit trail is drawn there), any other row with a card (a fired
    /// step's `ask_id` IS its card, 2026-09-27) on that card.
    private var focusCard: String? { entry.refKind == "action" ? entry.refID : entry.ask_id }
    var body: some View {
        #if targetEnvironment(macCatalyst)
        macBody
        #else
        phoneBody
        #endif
    }

    private func fetch() async {
        if let id = entry.thread_id { thread = try? await hub.thread(id) }
        if isProposedAction, let id = entry.refID {
            do { action = try await hub.action(id) } catch { self.error = error.localizedDescription }
        }
        if isOpenInstall, let id = entry.ask_id, !isMac {
            do { ask = try await hub.ask(id) } catch { self.error = error.localizedDescription }
        }
    }
    private var isMac: Bool {
        #if targetEnvironment(macCatalyst)
        true
        #else
        false
        #endif
    }

    @Environment(RefNav.self) private var nav

    /// "open rec": the rec on the Recs tab, as if tapped there - Recs lit,
    /// the back link leads to Recs.
    private func openRec() {
        guard entry.refKind == "rec", let id = entry.refID else { return }
        Task {
            do {
                let r = try await hub.rec(id)
                shut()
                nav.rec = r
                nav.tab = "recs"
            } catch { self.error = error.localizedDescription }
        }
    }

    #if targetEnvironment(macCatalyst)
    @Environment(\.openURL) private var openURL
    @State private var macInstalling = false
    /// What the panel's text measures, and what its composer measures: the
    /// sheet is exactly their sum (see `macBody`).
    @State private var macBodyHeight: CGFloat = 0
    @State private var macFootHeight: CGFloat = 0

    /// The console's panel (`calPanelHTML`, the owner 2026-09-29: "I want the same
    /// exact layout within the desktop app"): a head — the lane's swatch, the
    /// long day and time at 600, the lane's name · repeat grey, ✕ — over the
    /// agenda's own row (`calEntryHTML`): the 16 title with its ○ ✓ ✕, the
    /// when and the kind pill on the right, the text, then one grey line of
    /// who, session and live pills with the row's buttons at its end.
    ///
    /// As tall as its words, no taller (the owner 2026-10-01, 00:18: "there should
    /// be a lot less space here"): a 520 minimum left a homework row's panel
    /// two-thirds blank between the text and the composer. The body and the
    /// composer are measured and the sheet's frame is their sum; only a body
    /// past 640 scrolls (the console's panel never does).
    private var macBody: some View {
        let closed = CalCals.isClosed(entry)
        let bodyH: CGFloat = min(macBodyHeight, 640)
        let total: CGFloat = macBodyHeight > 0 ? bodyH + macFootHeight : 240
        return NavigationStack {
            VStack(spacing: 0) {
                ScrollView {
                    VStack(alignment: .leading, spacing: 0) {
                        macHead
                        Web.line.frame(height: 1)
                        VStack(alignment: .leading, spacing: 6) {
                            macTitleLine(closed: closed)
                            if let d = entry.detailShown, !d.isEmpty {
                                // Whole, not the list's two lines: the panel is where
                                // the full text is read.
                                StyledText(text: d, style: .callout, color: Web.muted)
                            }
                            if let s = entry.steps, !s.isEmpty {
                                CalStepsList(calID: entry.isItem ? entry.id : nil, steps: s)
                            }
                            macMetaLine(closed: closed)
                        }
                        .opacity(closed ? 0.62 : 1)
                        .padding(.vertical, 13).padding(.horizontal, 16)
                        if isProposedAction {
                            // The proposal's own card: Approve · Deny with what they do.
                            Group {
                                if let a = action { ApprovalCard(a: a, inThread: false) { shut() } }
                                else if error == nil { ProgressView().frame(maxWidth: .infinity) }
                            }
                            .padding(.horizontal, 16).padding(.bottom, 13)
                        }
                        if let error = error ?? respond?.error {
                            ErrorBanner(message: error).padding(.horizontal, 16).padding(.bottom, 13)
                        }
                    }
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { macBodyHeight = $0 }
                }
                .frame(height: macBodyHeight > 0 ? bodyH : nil)
                // The owner's step or homework: the composer under the row, as the
                // console's calStepBox / calHomeworkBox.
                if let r = respond {
                    VStack(alignment: .leading, spacing: 0) {
                        Web.line.frame(height: 1)
                        // One answer is no choice (a reminder's Read): the
                        // box alone, as RespondSheet draws it.
                        if r.subject.outcomes.count > 1 {
                            RespondChips(model: r).padding(.horizontal, 16).padding(.top, 10)
                        }
                        RespondBar(model: r) { shut() }
                    }
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { macFootHeight = $0 }
                }
            }
            .background(Web.panel)
            .toolbar(.hidden, for: .navigationBar)
            .task { await fetch() }
        }
        // The console's panel is 620 wide (`.cal-panel`; the owner 2026-09-30: "it
        // would be nice if it's just a little wider"); the height is the
        // measured content, no more — as a sheet, Catalyst kept the window at
        // the tallest it had been, so a reminder's panel was two-thirds blank
        // (the owner 2026-10-01, 01:58: "so much white space on top and on
        // bottom"); in the page (`macPanel`) the frame is the panel.
        .frame(width: 620, height: total)
    }

    /// "open session" leaves the panel for the Sessions page with that chat
    /// open on its card — the console's `openRef`, never a chat pushed
    /// inside the panel (the owner 2026-10-01, 00:18: "we took a session from a
    /// calendar invite and we made it really small right here… clicking
    /// open session should bring us over to the sessions page, right in the
    /// session, potentially at the card").
    private func macOpenSession(_ t: Thread) {
        shut()
        nav.card = OpenAsk(thread: t, message: nil, card: focusCard)
        nav.tab = "sessions"
    }

    private var macHead: some View {
        let long: String = parseDay(entry.day)?.formatted(.dateTime.weekday(.wide).month(.wide).day().year()) ?? ""
        let when: String = entry.soon == true && !CalCals.isClosed(entry) ? "Anytime · added \(long)"
            : !entry.day.isEmpty ? long + ((entry.at ?? "").isEmpty ? " · all day" : " · \(entry.at ?? "")")
            : "No date — anytime"
        let lane = CalCals.of(entry)
        return HStack(spacing: 10) {
            RoundedRectangle(cornerRadius: 3).fill(CalCals.shade(entry)).frame(width: 12, height: 12)
            VStack(alignment: .leading, spacing: 1) {
                Text(when).font(.system(size: 14, weight: .semibold))
                Text(lane.label + ((entry.repeat ?? "").isEmpty ? "" : " · " + (entry.repeat ?? "")))
                    .font(.system(size: 12.5)).foregroundStyle(Web.muted)
            }
            Spacer()
            Button { shut() } label: { Text("✕").font(.system(size: 15)) }
                .buttonStyle(CalWebButtonStyle()).help("Close")
                .keyboardShortcut(.cancelAction)
        }
        .padding(.vertical, 12).padding(.horizontal, 14)
    }

    /// `.spread`: the title left (16; ○ bold for an open owner step, ✓ grey
    /// when done, ✕ and struck when not happening), the when and the kind
    /// pill right, both grey at 12.5 — "overdue" red at 600 first.
    private func macTitleLine(closed: Bool) -> some View {
        let wont = calStruck(entry)
        let tick = closed ? (wont ? "✕" : "✓") : CalCals.of(entry).owner ? "○" : ""
        let text = entry.verb == nil && entry.kind == "rec" ? "Check back: " + entry.title : entry.label
        let when = entry.soon == true && !closed ? calAdded(entry) : (entry.at ?? "")
        return HStack(alignment: .firstTextBaseline, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 0) {
                if !tick.isEmpty { Text(tick).foregroundStyle(Web.muted).frame(width: 21, alignment: .leading) }
                Text(md(text))
                    .fontWeight(calIsOwner(entry) && !closed ? .bold : .regular)
                    .strikethrough(wont)
                    .foregroundStyle(closed ? Web.muted : Color.primary)
                    .fixedSize(horizontal: false, vertical: true)
                    // Drag-selectable like the detail under it.
                    .textSelection(.enabled)
            }
            .font(.system(size: 16))
            Spacer(minLength: 0)
            HStack(spacing: 4) {
                if entry.overdue == true && !closed {
                    Text("overdue").fontWeight(.semibold).foregroundStyle(calWebRed)
                    Text("·")
                }
                if !when.isEmpty { Text(when); Text("·") }
                WebTag(CalKind.label(entry), tint: CalCals.shade(entry))
            }
            .font(.system(size: 12.5)).foregroundStyle(Web.muted)
            .fixedSize()
        }
    }

    /// `.row.small.muted`: by whom and in which session (a record), repeat,
    /// goal, the session link with its live pills — then the row's buttons.
    private func macMetaLine(closed: Bool) -> some View {
        HStack(spacing: 6) {
            if entry.did == true {
                if let a = entry.actor { Text("by \(a)") }
                if let a = entry.actor, a.isEmpty == false, (entry.thread_title ?? "").isEmpty == false { Text("·") }
            }
            if let r = entry.repeat, !r.isEmpty { Text(r); Text("·") }
            if let g = entry.goal_id { Text(goals.first { $0.id == g }?.title ?? g) }
            if let t = thread {
                Button { macOpenSession(t) } label: {
                    Text(entry.did == true ? t.title : entry.refKind == "action" ? "open in session" : "open session")
                        .foregroundStyle(Web.accent).lineLimit(1)
                }
                .buttonStyle(.plain)
                .help("Go to the Sessions page with this chat open on its card")
            }
            if entry.refKind == "rec" {
                Button { openRec() } label: { Text("open rec").foregroundStyle(Web.accent) }
                    .buttonStyle(.plain)
                    .help("Go to the Recs page with this recommendation open")
            }
            ForEach(Array((entry.live ?? []).enumerated()), id: \.offset) { _, p in PillChip(pill: p) }
            Spacer(minLength: 8)
            macActions(closed: closed)
        }
        .font(.system(size: 12.5)).foregroundStyle(Web.muted)
        .padding(.top, 6)
    }

    /// The row's own buttons, the console's: a closed item says its state and
    /// keeps Reopen; an install is Install · Won't install; an item or an ask
    /// is Done · Dismiss. The owner's step and homework answer in the composer below;
    /// a proposal in its card.
    @ViewBuilder private func macActions(closed: Bool) -> some View {
        if closed {
            Text(entry.state)
            if entry.isItem {
                Button("Reopen") { Task { await resolve("scheduled") } }
                    .buttonStyle(CalWebButtonStyle())
                    .help("Put it back on the calendar (and the board, if it was due)")
            }
        } else if isProposedAction || respond != nil {
            EmptyView()
        } else if isOpenInstall {
            if entry.isMacInstall, let id = entry.ask_id {
                // The desktop app's own build (2026-09-30): the hub's `mac`
                // lane, as the chat card's Install — staged → restart now.
                Button(macInstalling ? "Installing…" : "Install") {
                    macInstalling = true
                    Task {
                        do {
                            let r = try await hub.appInstall(lane: "mac", ask: id, build: Ask.buildNumber(in: entry.title))
                            if r.staged == true { MacUpdate.shared.applyFromCard() } else { MacUpdate.shared.building = Ask.buildNumber(in: entry.title) }
                            shut()
                        } catch { self.error = error.localizedDescription; macInstalling = false }
                    }
                }
                .buttonStyle(CalWebButtonStyle(kind: .primary, fill: CalCals.install))
                .disabled(macInstalling)
                .help("Build it if it isn't already, then restart this app on it; the card closes itself")
            } else if let u = entry.installLink {
                Button("Install") {
                    openURL(u)
                    AppDelegate.push.install.tapped(entry.title)
                    Task {
                        if let a = entry.ask_id { _ = try? await hub.resolveAsk(a, state: "done", note: "tapped Install", by: "app") }
                        shut()
                    }
                }
                .buttonStyle(CalWebButtonStyle(kind: .primary, fill: CalCals.install))
                .help("Open the install page — the phone reports the new build and the card closes itself")
            }
            Button("Won't install") { Task { await resolve("dismissed") } }
                .buttonStyle(CalWebButtonStyle()).help("Skip this build")
        } else if entry.isItem || entry.ask_id != nil {
            // An ask answers from its session's chat bar, armed on the card
            // (the owner 2026-10-05, 23:40: "there isn't any sort of bar to respond").
            if let t = thread, let arm = askArm {
                Button("Respond") { shut(); nav.card = OpenAsk(thread: t, message: nil, card: focusCard, arm: arm); nav.tab = "sessions" }
                    .buttonStyle(CalWebButtonStyle(kind: .primary))
                    .help("Open its session with the chat bar replying to this card")
            }
            Button("Done") { Task { await resolve("done") } }.buttonStyle(CalWebButtonStyle())
            Button("Dismiss") { Task { await resolve("dismissed") } }.buttonStyle(CalWebButtonStyle())
        }
    }
    #endif

    private var phoneBody: some View {
        NavigationStack {
            List {
                if isProposedAction {
                    Section {
                        if let a = action {
                            ApprovalCard(a: a, inThread: false) { shut() }.cardRow()
                        } else if error == nil {
                            HStack { ProgressView(); Text("Loading the proposal…").font(.caption).foregroundStyle(.secondary) }
                        }
                    } header: { Text("Waiting on you") }
                }
                if isOpenInstall {
                    Section {
                        if let a = ask {
                            AskCard(a: a, goals: goals, reload: { shut() }).cardRow()
                        } else if error == nil {
                            HStack { ProgressView(); Text("Loading the build…").font(.caption).foregroundStyle(.secondary) }
                        }
                        Button(role: .destructive) { Task { await resolve("dismissed") } } label: { Label("Won't install", systemImage: "xmark.circle") }
                    } header: { Text("App update") }
                }
                Section {
                    CalEntryRow(entry: entry, goals: goals)
                    if let d = entry.detailShown, !d.isEmpty, !isOpenInstall { StyledText(text: d, style: .body) }
                    if let s = entry.steps, !s.isEmpty {
                        CalStepsList(calID: entry.isItem ? entry.id : nil, steps: s)
                    }
                    if entry.soon == true && entry.isOpen, let dd = parseDay(entry.day) {
                        LabeledContent("Added", value: dd.formatted(.dateTime.weekday(.wide).month(.abbreviated).day().year()))
                    } else if !entry.day.isEmpty, let dd = parseDay(entry.day) {
                        LabeledContent("When", value: dd.formatted(.dateTime.weekday(.wide).month(.abbreviated).day().year()) + (entry.at.map { $0.isEmpty ? "" : " \($0)" } ?? " (all day)"))
                    }
                    LabeledContent("State", value: entry.state)
                }
                if respond != nil {
                    // The owner's step or homework answers ON this page: the chips and
                    // the chat bar at its foot (below), never a second sheet
                    // with the same three choices.
                } else if isOpenInstall {
                    // The install cell above IS the buttons.
                } else if entry.isOpen && (entry.isItem || entry.ask_id != nil) {
                    Section {
                        if let t = thread, let arm = askArm {
                            NavigationLink { ThreadDetail(thread: t, focusCard: focusCard, armOnOpen: arm) } label: {
                                Label("Respond", systemImage: "arrowshape.turn.up.left.fill")
                            }
                        }
                        Button { Task { await resolve("done") } } label: { Label("Done", systemImage: "checkmark.circle.fill") }
                        Button(role: .destructive) { Task { await resolve("dismissed") } } label: { Label("Dismiss", systemImage: "xmark.circle") }
                    }
                } else if entry.isItem && entry.isClosed {
                    Section {
                        Button { Task { await resolve("scheduled") } } label: { Label("Reopen", systemImage: "arrow.uturn.backward.circle") }
                    }
                }
                if entry.refKind == "rec" {
                    Section {
                        Button { openRec() } label: { Label("Open rec", systemImage: "lightbulb") }
                    }
                }
                if let t = thread {
                    Section {
                        // An action row lands ON its card in the session (the
                        // audit trail is drawn there), via `ref`, not the id.
                        NavigationLink { ThreadDetail(thread: t, focusCard: focusCard) } label: {
                            HStack(spacing: 6) {
                                Label(t.title, systemImage: "bubble.left.and.bubble.right")
                                // What it is doing right now — the row's `live`
                                // pills, the board's own words.
                                ForEach(Array((entry.live ?? []).enumerated()), id: \.offset) { _, p in PillChip(pill: p) }
                            }
                        }
                    } header: { Text("Session") }
                }
                if let error = error ?? respond?.error { Section { ErrorBanner(message: error) } }
            }
            .safeAreaInset(edge: .bottom) {
                // No inner page. Homework: Did it + Send over an empty box
                // closes it and wakes nobody; words or a photo go to a session
                // named for it. The owner's step closes with or without words. Sent → this sheet goes.
                if let r = respond {
                    VStack(alignment: .leading, spacing: 0) {
                        // A reminder's one answer draws no chip.
                        if r.subject.outcomes.count > 1 {
                            RespondChips(model: r).padding(.horizontal, 12).padding(.top, 10)
                        }
                        RespondBar(model: r) { shut() }
                    }.background(.bar)
                }
            }
            .navigationTitle(entry.verb ?? CalKind.label(entry).capitalized)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Close") { shut() } } }
            .task { await fetch() }
        }
    }

    private func resolve(_ state: String) async {
        do {
            if entry.isItem { _ = try await hub.resolveCalItem(entry.id, state: state) }
            else if let a = entry.ask_id { _ = try await hub.resolveAsk(a, state: state) }
            shut()
        } catch { self.error = error.localizedDescription }
    }
}

/// An item's steps: one line each in the calendar's glyphs, with its own
/// Did it · Skip, and Undo once closed. The hub closes the item when the last
/// one does; the list keeps the answer it got back. Drawn on the calendar's
/// page and panel and on the item's chat card (AskCards). calID nil = read-only
/// (a coming row).
/// `stage` (the chat card): Did it · Skip · Reply arm the chat bar instead,
/// and nothing moves until Send. The rows are then the card's own, redrawn as
/// it reloads; on the phone their buttons sit under the words (cardRows).
struct StepStage {
    /// Each step's pick on the bar, by step number, so the rows redraw as the
    /// bar changes.
    let armed: [Int: String]
    let arm: (CalStep, String) -> Void
}

struct CalStepsList: View {
    @Environment(HubClient.self) private var hub
    let calID: String?
    let given: [CalStep]
    var stage: StepStage? = nil
    @State private var answered: [CalStep]?
    @State private var error: String?

    init(calID: String?, steps: [CalStep], stage: StepStage? = nil) {
        self.calID = calID; given = steps; self.stage = stage
    }

    private var steps: [CalStep] { answered ?? given }

    var body: some View {
        #if targetEnvironment(macCatalyst)
        rows
        #else
        if calID != nil, let stage { cardRows(stage) } else { rows }
        #endif
    }

    #if !targetEnvironment(macCatalyst)
    /// A chat card's steps on the phone: the words take the card's width,
    /// their buttons the line below, a hairline between steps. Beside the
    /// words, three buttons left them a third of the row.
    private func cardRows(_ stage: StepStage) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(steps) { s in
                Divider()
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    Group {
                        if s.isOpen { Image(systemName: "circle") } else { Text(s.glyph) }
                    }.foregroundStyle(.secondary).frame(width: 18)
                    VStack(alignment: .leading, spacing: 8) {
                        Text(s.title)
                            .strikethrough(s.mark == "wont")
                            .foregroundStyle(s.isOpen ? .primary : .secondary)
                            .fixedSize(horizontal: false, vertical: true)
                        if s.isOpen {
                            HStack(spacing: 6) {
                                staged(s, "done", "Did it", stage)
                                staged(s, "wont", "Skip", stage)
                                staged(s, "", "Reply", stage)
                            }
                        }
                    }
                    Spacer(minLength: 0)
                    if !s.isOpen { Text(s.state).font(.caption).foregroundStyle(.secondary) }
                }
                .font(.subheadline)
                .padding(.vertical, 10)
            }
            if let error { Text(error).font(.caption).foregroundStyle(.red) }
        }
    }
    #endif

    private var rows: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(steps) { s in
                HStack(spacing: 8) {
                    Text(s.glyph).foregroundStyle(.secondary).frame(width: 16)
                    Text(s.title)
                        .strikethrough(s.mark == "wont")
                        .foregroundStyle(s.isOpen ? .primary : .secondary)
                    Spacer(minLength: 4)
                    if calID != nil, let stage {
                        if s.isOpen {
                            staged(s, "done", "Did it", stage)
                            staged(s, "wont", "Skip", stage)
                            staged(s, "", "Reply", stage)
                        } else {
                            Text(s.state).font(.caption).foregroundStyle(.secondary)
                        }
                    } else if calID != nil {
                        if s.isOpen {
                            Button("Did it") { Task { await close(s.n, "done") } }.buttonStyle(.bordered).controlSize(.small)
                                .accessibilityIdentifier("step-\(s.n)-done")
                            Button("Skip") { Task { await close(s.n, "wont") } }.buttonStyle(.bordered).controlSize(.small)
                                .accessibilityIdentifier("step-\(s.n)-skip")
                        } else {
                            Text(s.state).font(.caption).foregroundStyle(.secondary)
                            Button("Undo") { Task { await close(s.n, "open") } }.buttonStyle(.borderless).controlSize(.small)
                                .accessibilityIdentifier("step-\(s.n)-undo")
                        }
                    }
                }
                .font(.subheadline)
            }
            if let error { Text(error).font(.caption).foregroundStyle(.red) }
        }
    }

    /// One staged button: filled while it is the step's pick on the bar.
    /// Picked or not it is one drawn shape in one font, so a pick changes the
    /// fill only and the button keeps its size. Its own fill: a system
    /// prominent button greys out in a window that is not key.
    private func staged(_ s: CalStep, _ v: String, _ label: String, _ stage: StepStage) -> some View {
        let id = "step-\(s.n)-\(v.isEmpty ? "reply" : v == "done" ? "done" : "skip")"
        let on = stage.armed[s.n] == v
        return Button { stage.arm(s, v) } label: {
            #if targetEnvironment(macCatalyst)
            Text(label).font(.caption.weight(.medium)).foregroundStyle(on ? Color.white : Color.primary)
                .padding(.horizontal, 8).padding(.vertical, 3)
                .background(on ? AnyShapeStyle(Web.accent) : AnyShapeStyle(.fill.tertiary), in: RoundedRectangle(cornerRadius: 5))
            #else
            Text(label).font(.subheadline.weight(.medium)).foregroundStyle(on ? Color.white : Color.primary)
                .padding(.horizontal, 10).padding(.vertical, 6)
                .background(on ? AnyShapeStyle(Color.accentColor) : AnyShapeStyle(.fill.tertiary), in: Capsule())
            #endif
        }.buttonStyle(.plain).accessibilityIdentifier(id)
    }

    private func close(_ n: Int, _ outcome: String) async {
        guard let id = calID else { return }
        do {
            let it = try await hub.closeCalStep(id, n: n, outcome: outcome)
            answered = it.steps ?? steps
            error = nil
        } catch { self.error = error.localizedDescription }
    }
}
