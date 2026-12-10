import SwiftUI
import LiveTransCore

private struct GreetingWidthKey: PreferenceKey {
    static var defaultValue: CGFloat = 0
    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) {
        value = nextValue()
    }
}

/// 主界面。单向播报空闲态是 466:31136，语言转盘在 `LanguageDial`；
/// 面对面空闲态是 466:32400，底栏在 `FaceToFaceBar`。
///
/// 还没做、不要在这一步补的部分：面对面翻译中的上下分屏字幕（21:15858）、
/// 录音呼吸、历史刻度条。状态胶囊在 `StatusCapsule`（静态，没有伸缩动效）。
/// 菜单键进「我的」（`AccountCenterView`），存档键进历史（`HistorySheet`）：这两处设计稿还没出，
/// 先照师兄安卓端的结构用系统原生界面顶上（DECISIONS 2026-12-06）。
struct MainView: View {
    @EnvironmentObject private var app: AppModel
    @ObservedObject var translator: TranslationController
    /// 后端开通的语言。进主界面取，没取到回前台再试；截图模式固定内置四种、不联网。
    @ObservedObject private var languages = SupportedLanguagesStore.app
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.scenePhase) private var scenePhase

    @State private var source = DialLanguage.chinese
    @State private var target = DialLanguage.english
    @State private var editing: DialSide?
    @State private var mode: MainMode = .broadcast
    @State private var showArchive = false
    @State private var accountCenter: AccountCenterModel?
    /// 面对面翻译中（师兄安卓端的对话界面，原生控件）。
    @State private var showConversation = false
    @State private var recordTicks = 0
    /// 只给截图入口用：固定显示某一态的胶囊，不看会话状态。
    private let capsulePreview: StatusCapsulePreview?
    /// 只给截图入口用：底栏录音键固定在「录音中」，呼吸冻结在某一刻。
    private let keyPreview: RecordKeyPreview?

    init(translator: TranslationController, opensDial: Bool = false, faceToFace: Bool = false,
         initialTarget: DialLanguage? = nil, capsulePreview: StatusCapsulePreview? = nil,
         keyPreview: RecordKeyPreview? = nil) {
        self.translator = translator
        self.capsulePreview = capsulePreview
        self.keyPreview = keyPreview
        if let initialTarget { _target = State(initialValue: initialTarget) }
        if let language = Self.launchLanguage("-LTSourceLanguage") { _source = State(initialValue: language) }
        if let language = Self.launchLanguage("-LTLanguage") { _target = State(initialValue: language) }
        if opensDial { _editing = State(initialValue: .target) }
        if faceToFace { _mode = State(initialValue: .faceToFace) }
    }

    /// 底栏顶和打开选语言后可点收起的区域高度（393 画板）。
    private var barTop: CGFloat {
        switch mode {
        case .broadcast: 593
        case .faceToFace: FaceToFaceLayout.barTop
        }
    }

    private var openTop: CGFloat {
        switch mode {
        case .broadcast: 520
        case .faceToFace: FaceToFaceLayout.rulerTop
        }
    }

    /// 没有字幕就一直显示问候语。拒绝麦克风只是失败，不能把问候语收掉。
    private var showsGreeting: Bool {
        translator.lines.isEmpty
    }

    var body: some View {
        GeometryReader { proxy in
            let w = proxy.size.width
            let h = proxy.size.height
            // 393×852 画板坐标。CI 固定用 iPhone 15 Pro，这里按画板比例铺到实际屏幕。
            let sx = w / 393
            let sy = h / 852
            ZStack(alignment: .topLeading) {
                LT.Color.page
                if showsGreeting {
                    // 整行居中，标志和文字间距 17。默认 Good morning 时左缘落在 SPEC 的 49.77。
                    HStack(spacing: 17 * sx) {
                        greetingMark
                            .frame(width: 40.46 * sx, height: 35.7 * sy)
                        GreetingLine(text: greetingText, size: 34 * sx)
                    }
                    .fixedSize()
                    // 字宽按比例收进布局之后，Good morning 落在画板中心。
                    // Night owl 还偏左约 0.67pt，再补这一点。
                    // 面对面的问候语整行下移 100（466:32400 顶 394）。
                    .position(x: w / 2 + (greetingText == "Good morning" ? 0 : 0.67 * sx),
                              y: (mode == .faceToFace ? FaceToFaceLayout.greetingCenterY : 319) * sy)
                    .allowsHitTesting(false)
                    Color.clear
                        .frame(width: w, height: (editing == nil ? barTop : openTop) * sy)
                        .contentShape(Rectangle())
                        .onTapGesture {
                            guard editing != nil else { return }
                            withAnimation(LT.Motion.expand(reduceMotion)) { editing = nil }
                        }
                } else {
                    // TODO: 翻译中的字幕视口、顶部渐隐和右侧刻度条按 466:31655 重做。
                    // TODO: 面对面翻译中按 21:15858 做上下分屏（上半旋转 180°）。这一步仍用单向的字幕列表。
                    subtitles
                        .padding(.top, 148 * sy)
                        .padding(.bottom, h - barTop * sy)
                }
                menuButton
                    .position(x: 48 * sx, y: 111 * sy)
                // 状态胶囊：右缘 371（右边距 22，和菜单键左边距对称），顶 85，393 原生尺寸。
                statusCapsule
                    .padding(.top, 85 * sy)
                    .padding(.trailing, 22 * sx)
                    .frame(width: w, height: h, alignment: .topTrailing)
                if let status = interimStatus {
                    Text(status)
                        .font(LTFont.han(15 * sx, .medium))
                        .foregroundStyle(LT.Color.secondary)
                        .lineLimit(1)
                        .position(x: w - 90 * sx, y: 111 * sy)
                }
                // 两种模式互相切换都不加动画（466:32400 的转场注释：点同传键返回上一屏，无动画）。
                switch mode {
                case .broadcast:
                    LanguageDial(source: $source,
                                 target: $target,
                                 editing: $editing,
                                 languagesEnabled: !translator.isActive,
                                 enabledLanguages: languages.enabledCodes,
                                 isRecording: translator.isActive || keyPreview != nil,
                                 // 已暂停显示橙点（Figma 21:6237）；只有「录音中」有呼吸光环。
                                 isPaused: translator.isPaused,
                                 isBreathing: translator.capsuleState == .recording || keyPreview != nil,
                                 breathFrozenAt: keyPreview?.frozenAt,
                                 onRecord: toggleRecording,
                                 onArchive: { showArchive = true },
                                 onFaceToFace: { switchMode(to: .faceToFace) })
                case .faceToFace:
                    FaceToFaceBar(source: $source,
                                  target: $target,
                                  editing: $editing,
                                  languagesEnabled: !translator.isActive,
                                  enabledLanguages: languages.enabledCodes,
                                  isRecording: translator.isActive || keyPreview != nil,
                                  // 面对面没有胶囊：会话在收音就有呼吸光环。
                                  isBreathing: translator.phase == .listening || keyPreview != nil,
                                  breathFrozenAt: keyPreview?.frozenAt,
                                  onRecord: toggleRecording,
                                  onArchive: { showArchive = true },
                                  onBroadcast: { switchMode(to: .broadcast) })
                }
            }
            .frame(width: w, height: h)
        }
        .ignoresSafeArea()
        .sensoryFeedback(.impact(weight: .medium), trigger: recordTicks)
        .task { await loadLanguages() }
        // 第一次没取到（例如国区联网授权弹窗还没点）时，回到前台再试；已经取到过就不再联网。
        .onChange(of: scenePhase) { _, phase in
            if phase == .active { Task { await loadLanguages() } }
        }
        .onChange(of: languages.list) { _, _ in reconcileSelection() }
        .sheet(isPresented: $showArchive) {
            HistorySheet(store: app.history)
        }
        .sheet(item: $accountCenter) { model in
            AccountCenterView(model: model, history: app.history)
        }
        .fullScreenCover(isPresented: $showConversation) {
            FaceToFaceConversationView(translator: translator, near: source, far: target,
                                       onStart: { side in startConversation(side, continuing: true) },
                                       onClose: {
                                           translator.stop()
                                           showConversation = false
                                       })
        }
    }

    // MARK: - 顶栏

    /// 466:31136 菜单键：52×52，原点 (22, 85)，图标 26，填充 rgba(249,249,247,0.2)，阴影 0 4 14。
    private var menuButton: some View {
        // 订阅方案页 2026-12-06 撤下（Ralph：先别做），代码留在 App/Subscriptions，入口去掉。
        // 设计稿的侧边菜单（按项目分组的最近对话，行高 60）还没做，先打开「我的」：退出登录、删除账户都在里面。
        Button {
            accountCenter = app.makeAccountCenter()
        } label: {
            FigmaIcon.menu()
                .frame(width: 26, height: 26)
                .scaleEffect(x: 21.33 / 22.0, y: 1, anchor: .center)
                .frame(width: 52, height: 52)
                .background(Circle().fill(LT.Color.glassTint))
                .overlay {
                    // 466:31136 的玻璃边：大约 0.7pt。左上最亮，右下还有一圈淡的反光。
                    // 色标挪到 `LT.glassEdgeStops`（数值没变），状态胶囊也用同一套。
                    Circle().strokeBorder(LT.glassEdge, lineWidth: 0.75)
                }
                .shadow(color: .black.opacity(0.28), radius: 7, y: 4)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("菜单")
    }

    /// 截图入口显示固定胶囊；正常流程只在单向播报、会话已经收音时显示，状态跟着控制器走：
    /// 暂停优先，其次录音中，否则翻译中。计时每秒刷新一次。
    @ViewBuilder private var statusCapsule: some View {
        if let capsulePreview {
            StatusCapsule(state: capsulePreview.state, timer: capsulePreview.timer)
        } else if mode == .broadcast, let state = translator.capsuleState {
            // 面对面翻译中（完整原型 80:7513）里胶囊是隐藏的（不透明度 0），所以只在单向播报显示。
            TimelineView(.periodic(from: .now, by: 1)) { context in
                StatusCapsule(state: state,
                              timer: translator.elapsedText(at: context.date),
                              // 胶囊里两个圆键怎么对应「录音」是最小的开关映射，待确认。
                              onStopRecording: { translator.setRecording(false) },
                              onEndAndSave: { translator.endAndSave() },
                              onStartRecording: { translator.setRecording(true) })
            }
        }
    }

    private var interimStatus: String? {
        switch translator.phase {
        case .idle, .listening: return app.history.saveFailed ? "部分文字未能保存到本机" : nil
        case .connecting: return "连接中"
        case .failed(let message): return message
        }
    }

    // MARK: - 问候语 / 字幕

    /// Literata 34 的墨迹比字框宽，横向收到 233.67/235，并把布局宽度收成墨迹宽度，整行才居中。
    private struct GreetingLine: View {
        var text: String
        var size: CGFloat
        private let factor: CGFloat = 233.67 / 235.0
        @State private var rawWidth: CGFloat = 0

        var body: some View {
            Text(text)
                .font(LTFont.literata(size))
                .foregroundStyle(LT.Color.text)
                .lineLimit(1)
                .fixedSize()
                .background {
                    GeometryReader { proxy in
                        Color.clear.preference(key: GreetingWidthKey.self, value: proxy.size.width)
                    }
                }
                .onPreferenceChange(GreetingWidthKey.self) { rawWidth = $0 }
                .scaleEffect(x: factor, y: 1, anchor: .leading)
                .padding(.trailing, -rawWidth * (1 - factor))
                .accessibilityIdentifier("greeting")
        }
    }

    /// 点阵标志在 393 画板上的墨迹框是 (50, 301, 40.5×35.7)，填色用设计稿的橙色。
    private var greetingMark: some View {
        FigmaIcon.logo
            .accessibilityHidden(true)
    }

    /// 问候语跟时间走，文案保持设计稿的英文。截图把状态栏锁在 9:41，所以固定成 Good morning。
    private var greetingText: String {
        let args = ProcessInfo.processInfo.arguments
        if let index = args.firstIndex(of: "-LTGreeting"), index + 1 < args.count {
            return args[index + 1]
        }
        if LaunchScreen.name?.hasPrefix("main") == true { return "Good morning" }
        let hour = Calendar.current.component(.hour, from: Date())
        switch hour {
        case 5..<12: return "Good morning"
        case 12..<18: return "Good afternoon"
        case 18..<22: return "Good evening"
        default: return "Night owl mode"
        }
    }

    /// `-LTLanguage uk` / `-LTSourceLanguage de` 让截图把转盘停在指定语言上。
    private static func launchLanguage(_ flag: String) -> DialLanguage? {
        let args = ProcessInfo.processInfo.arguments
        guard let index = args.firstIndex(of: flag), index + 1 < args.count else { return nil }
        let token = args[index + 1]
        return DialLanguage.all.first { $0.id == token || $0.code.compare(token, options: .caseInsensitive) == .orderedSame }
    }

    private var subtitles: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 20) {
                    ForEach(Array(translator.lines.enumerated()), id: \.element.id) { index, line in
                        let isLatest = index == translator.lines.count - 1
                        VStack(alignment: .leading, spacing: 6) {
                            Text(line.source)
                                .font(LTFont.han(17, .bold, relativeTo: .body))
                                .foregroundStyle(isLatest ? LT.Color.text : LT.Color.archiveSecondary)
                            if !line.translation.isEmpty {
                                Text(line.translation)
                                    .font(LTFont.sora(17, .semibold))
                                    .foregroundStyle(isLatest ? LT.Color.text : LT.Color.archiveSecondary)
                            }
                        }
                        .id(line.id)
                    }
                }
                .padding(.horizontal, 22)
                .padding(.top, 28)
                .padding(.bottom, 12)
            }
            .scrollIndicators(.hidden)
            .onChange(of: translator.lines.last) { previous, latest in
                guard let latest else { return }
                if previous?.id == latest.id {
                    proxy.scrollTo(latest.id, anchor: .bottom)
                } else {
                    withAnimation(.easeOut(duration: 0.25)) { proxy.scrollTo(latest.id, anchor: .bottom) }
                }
            }
        }
    }

    /// 换模式时收起正在改的语言，不带动画。翻译进行中不换。
    private func switchMode(to next: MainMode) {
        guard !translator.isActive, mode != next else { return }
        var transaction = Transaction()
        transaction.disablesAnimations = true
        withTransaction(transaction) {
            editing = nil
            mode = next
        }
    }

    // MARK: - 可用语言

    /// 进主界面、回到前台时取语言名单（成功过就不再取）。预览访客和截图模式不联网（截图模式的名单是固定的，这里直接返回）。
    private func loadLanguages() async {
        #if DEBUG || PREVIEW_BYPASS
        if app.previewGuest != nil { return }
        #endif
        reconcileSelection()
        let api = app.api
        await languages.refreshOnce { try await api.languages() }
    }

    /// 名单变了以后，源或目标语言没开通就换成开通的（优先中文 / 英语）。
    /// 截图和界面测试用固定名单，`-LTLanguage` 指定的语言原样保留。
    private func reconcileSelection() {
        guard languages.source != .fixed, !translator.isActive else { return }
        let enabled = languages.enabledCodes
        let usable = DialLanguage.all.filter { $0.isEnabled(in: enabled) }
        if !source.isEnabled(in: enabled) {
            let preferred = DialLanguage.chinese
            source = preferred.isEnabled(in: enabled) && preferred != target ? preferred : (usable.first { $0 != target } ?? source)
        }
        if !target.isEnabled(in: enabled) {
            let preferred = DialLanguage.english
            target = preferred.isEnabled(in: enabled) && preferred != source ? preferred : (usable.first { $0 != source } ?? target)
        }
    }

    // MARK: - 翻译

    /// 面对面里换一方说：正在说的那一方先结束，再按这一方的方向开一次。
    /// `continuing`：对话界面里的话筒和「重新开始」都算同一次对话，存档里是一条。
    private func startConversation(_ side: TranslationController.Side, continuing: Bool) {
        if translator.isActive { translator.stop() }
        let from = side == .near ? source : target
        let to = side == .near ? target : source
        Task {
            await translator.start(source: from.bcp47, target: to.bcp47, kind: .faceToFace, side: side,
                                   continuesHistory: continuing)
        }
    }

    private func toggleRecording() {
        recordTicks += 1
        // Figma 21:6108：单向播报会话中点底栏录音键 → 已暂停；已暂停再点 → 继续（DECISIONS 2026-11-27）。
        // 结束只走胶囊里的「结束并保存」。面对面没有胶囊，仍是开始 / 结束；连接中仍可取消。
        if mode == .faceToFace, !translator.isActive {
            // 面对面：进对话界面，先由拿手机的人说。
            showConversation = true
            startConversation(.near, continuing: false)
            return
        }
        if mode == .broadcast, translator.phase == .listening {
            if translator.isPaused {
                translator.resume()
            } else {
                translator.pause()
            }
        } else if translator.isActive {
            translator.stop()
        } else {
            let kind: HistorySessionRecord.Kind = mode == .faceToFace ? .faceToFace : .solo
            Task { await translator.start(source: source.bcp47, target: target.bcp47, kind: kind) }
        }
    }
}
