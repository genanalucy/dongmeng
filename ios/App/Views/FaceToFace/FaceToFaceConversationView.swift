import SwiftUI
import LiveTransCore

/// 面对面翻译中。设计稿（21:15858 上下分屏）还没做，先照师兄安卓端 `ui/facetoface/FaceToFaceScreen.kt`、
/// `ConversationTimeline.kt` 用系统原生控件顶上：
/// - 「对话视图」：一条时间线，我方的气泡靠左、对方的靠右；气泡上面原文、下面译文（橙色、字号大一点）。
/// - 「面对面视图」：上下两半，上半给对面的人看（整体转 180°），每半只显示单语：自己说的显示原文，对方说的显示译文。
/// - 底部两个话筒：我方（说源语言）、对方（说目标语言）。点一边开始收音，再点停止；点另一边就换人说。
///
/// 后端协议里没有「说话方」：换人说就结束这次、按反方向重新开一次（后端每个账户同时只留一个会话，新的会顶掉旧的）。
/// 安卓端是同一个授权里每按一次话筒开一条新连接，iOS 这一版先每次重新申请授权（DECISIONS 2026-12-06）。
struct FaceToFaceConversationView: View {
    enum Layout: String, CaseIterable, Identifiable {
        case conversation = "对话视图"
        case split = "面对面视图"
        var id: String { rawValue }
    }

    @ObservedObject var translator: TranslationController
    let near: DialLanguage
    let far: DialLanguage
    var onStart: (TranslationController.Side) -> Void
    var onClose: () -> Void
    @State private var layout: Layout

    init(translator: TranslationController, near: DialLanguage, far: DialLanguage, initialLayout: Layout = .conversation,
         onStart: @escaping (TranslationController.Side) -> Void, onClose: @escaping () -> Void) {
        self.translator = translator
        self.near = near
        self.far = far
        self.onStart = onStart
        self.onClose = onClose
        _layout = State(initialValue: initialLayout)
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                if case .failed(let message) = translator.phase {
                    errorBanner(message)
                }
                switch layout {
                case .conversation: conversation
                case .split: split
                }
            }
            .navigationTitle(layout == .conversation ? "对话" : "面对面")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Menu {
                        Picker("视图", selection: $layout) {
                            ForEach(Layout.allCases) { Text($0.rawValue).tag($0) }
                        }
                    } label: {
                        Label("视图", systemImage: layout == .conversation ? "text.bubble" : "rectangle.split.1x2")
                    }
                    .accessibilityIdentifier("f2f.layout")
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("结束") { onClose() }
                        .bold()
                        .accessibilityIdentifier("f2f.end")
                }
            }
        }
    }

    // MARK: - 对话视图

    private var conversation: some View {
        VStack(spacing: 0) {
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(spacing: 12) {
                        ForEach(translator.lines) { line in
                            BilingualBubble(line: line, language: language(of: line))
                                .frame(maxWidth: .infinity, alignment: line.side == .near ? .leading : .trailing)
                                .id(line.id)
                        }
                        if translator.lines.isEmpty {
                            Text("点下面的话筒开始说话。")
                                .foregroundStyle(.secondary)
                                .padding(.top, 60)
                        }
                    }
                    .padding()
                }
                .onChange(of: translator.lines.last) { previous, latest in
                    guard let latest else { return }
                    if previous?.id == latest.id {
                        proxy.scrollTo(latest.id, anchor: .bottom)
                    } else {
                        withAnimation(.easeOut(duration: 0.25)) { proxy.scrollTo(latest.id, anchor: .bottom) }
                    }
                }
            }
            Divider()
            HStack(spacing: 16) {
                micButton(.near)
                micButton(.far)
            }
            .padding()
        }
    }

    // MARK: - 面对面视图

    private var split: some View {
        VStack(spacing: 0) {
            half(.far)
                .rotationEffect(.degrees(180))
            Divider()
            half(.near)
        }
    }

    /// 一半：这一方看到的单语气泡 + 这一方的话筒（话筒在靠自己的一边）。
    private func half(_ side: TranslationController.Side) -> some View {
        VStack(spacing: 0) {
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(spacing: 10) {
                        ForEach(translator.lines) { line in
                            let own = line.side == side
                            let text = own ? line.source : line.translation
                            if !text.isEmpty {
                                Text(text)
                                    .font(own ? .body : .title3)
                                    .foregroundStyle(own ? Color.primary : LT.Color.accentLight)
                                    .padding(12)
                                    .background(own ? Color(.secondarySystemBackground) : Color(.tertiarySystemBackground),
                                                in: RoundedRectangle(cornerRadius: 14))
                                    .frame(maxWidth: .infinity, alignment: own ? .trailing : .leading)
                                    .id(line.id)
                            }
                        }
                    }
                    .padding()
                }
                .onChange(of: translator.lines.last) { _, latest in
                    if let latest { proxy.scrollTo(latest.id, anchor: .bottom) }
                }
            }
            micButton(side)
                .padding()
        }
        .frame(maxHeight: .infinity)
    }

    // MARK: - 话筒

    private func micButton(_ side: TranslationController.Side) -> some View {
        let language = side == .near ? near : far
        let isMine = translator.side == side && translator.isActive
        let listening = isMine && translator.phase == .listening
        return Button {
            if isMine {
                translator.stop()
            } else {
                onStart(side)
            }
        } label: {
            VStack(spacing: 6) {
                Image(systemName: listening ? "stop.circle.fill" : "mic.circle.fill")
                    .font(.system(size: 44))
                    .symbolEffect(.pulse, isActive: listening)
                Text(language.displayName).font(.headline)
                Text(status(side, isMine: isMine))
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 10)
            .background(isMine ? LT.Color.accent.opacity(0.18) : Color(.secondarySystemBackground),
                        in: RoundedRectangle(cornerRadius: 18))
        }
        .buttonStyle(.plain)
        .tint(side == .near ? LT.Color.accent : LT.Color.primaryButton)
        .accessibilityIdentifier(side == .near ? "f2f.mic.near" : "f2f.mic.far")
    }

    private func status(_ side: TranslationController.Side, isMine: Bool) -> String {
        let who = side == .near ? "我方" : "对方"
        guard isMine else { return "\(who) · 点一下开始说" }
        switch translator.phase {
        case .connecting: return "\(who) · 连接中"
        case .listening: return "\(who) · 收音中"
        case .idle, .failed: return "\(who) · 点一下开始说"
        }
    }

    private func language(of line: TranslationController.Line) -> (source: DialLanguage, target: DialLanguage) {
        line.side == .near ? (near, far) : (far, near)
    }

    private func errorBanner(_ message: String) -> some View {
        HStack {
            Image(systemName: "exclamationmark.triangle.fill")
            Text(message).lineLimit(2)
            Spacer()
            Button("重新开始翻译") { onStart(translator.side) }
                .bold()
        }
        .font(.subheadline)
        .foregroundStyle(.white)
        .padding(12)
        .background(LT.Color.danger)
    }
}

/// 对话视图里的一轮：原文在上，分隔线，译文在下（橙色、大一点）。
private struct BilingualBubble: View {
    let line: TranslationController.Line
    let language: (source: DialLanguage, target: DialLanguage)

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(line.source.isEmpty ? "…" : line.source)
                .font(.body)
            Divider()
            Text(line.translation.isEmpty ? "…" : line.translation)
                .font(.title3)
                .foregroundStyle(LT.Color.accentLight)
        }
        .padding(12)
        .frame(maxWidth: 300, alignment: .leading)
        .background(Color(.secondarySystemBackground), in: RoundedRectangle(cornerRadius: 16))
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(language.source.displayName)：\(line.source)。\(language.target.displayName)：\(line.translation)")
        .accessibilityIdentifier(line.side == .near ? "f2f.bubble.near" : "f2f.bubble.far")
    }
}
