import SwiftUI
import UniformTypeIdentifiers

struct ChatsView: View {
    @EnvironmentObject var repo: MessengerRepository
    @State private var showNewDirect = false
    @State private var showNewGroup = false
    @State private var peerPub = ""
    @State private var alias = ""
    @State private var groupTitle = ""
    @State private var groupMembers = ""
    @State private var errorText = ""

    var body: some View {
        NavigationStack {
            List {
                Section {
                    Text(repo.statusMessage)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }

                if repo.chats.isEmpty {
                    Section {
                        VStack(alignment: .leading, spacing: 6) {
                            Text("No conversations yet").font(.headline)
                            Text("Start a direct chat or E2EE group, or link your RosariaConnect Wallet in Settings.")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        .padding(.vertical, 8)
                    }
                } else {
                    ForEach(repo.chats) { chat in
                        NavigationLink(value: chat) {
                            HStack(spacing: 10) {
                                Text(chat.kind == "group" ? "GRP" : "DM")
                                    .font(.caption2.bold())
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 3)
                                    .background(chat.kind == "group" ? MessengerTheme.warning.opacity(0.25) : MessengerTheme.accent.opacity(0.2))
                                    .foregroundStyle(chat.kind == "group" ? MessengerTheme.warning : MessengerTheme.accent)
                                    .clipShape(Capsule())

                                VStack(alignment: .leading, spacing: 3) {
                                    HStack {
                                        Text(chat.title.isEmpty ? MessengerTheme.shortHex(chat.peerPub ?? "") : chat.title)
                                            .font(.headline)
                                        Spacer()
                                        Text(MessengerTheme.formatTime(chat.lastMsgAt))
                                            .font(.caption2)
                                            .foregroundStyle(.secondary)
                                    }
                                    HStack {
                                        Text(chat.lastMsgPreview.isEmpty ? MessengerTheme.shortHex(chat.peerPub ?? "") : chat.lastMsgPreview)
                                            .font(.subheadline)
                                            .foregroundStyle(.secondary)
                                            .lineLimit(1)
                                        Spacer()
                                        if chat.unreadCount > 0 {
                                            Text("\(chat.unreadCount)")
                                                .font(.caption2.bold())
                                                .padding(.horizontal, 7)
                                                .padding(.vertical, 2)
                                                .background(MessengerTheme.accent)
                                                .foregroundStyle(.black)
                                                .clipShape(Capsule())
                                        }
                                    }
                                }
                            }
                        }
                        .swipeActions {
                            Button(role: .destructive) {
                                repo.deleteChat(chat.chatId)
                            } label: {
                                Label("Delete", systemImage: "trash")
                            }
                        }
                    }
                }
            }
            .navigationTitle("Rosaria Messenger")
            .navigationDestination(for: ChatItem.self) { chat in
                ChatThreadView(chat: chat)
            }
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        repo.syncRelays()
                    } label: {
                        Image(systemName: "arrow.triangle.2.circlepath")
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Menu {
                        Button("New Direct Chat") { showNewDirect = true }
                        Button("New E2EE Group") { showNewGroup = true }
                    } label: {
                        Image(systemName: "square.and.pencil")
                    }
                }
            }
            .refreshable {
                repo.syncRelays()
            }
            .sheet(isPresented: $showNewDirect) {
                NavigationStack {
                    Form {
                        TextField("Peer Messenger PubKey (66 hex)", text: $peerPub)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                        TextField("Alias (optional)", text: $alias)
                        if !errorText.isEmpty {
                            Text(errorText).foregroundStyle(.red).font(.caption)
                        }
                    }
                    .navigationTitle("New Direct Chat")
                    .toolbar {
                        ToolbarItem(placement: .cancellationAction) {
                            Button("Cancel") { showNewDirect = false }
                        }
                        ToolbarItem(placement: .confirmationAction) {
                            Button("Open") {
                                repo.openDirectChat(peerPub: peerPub, alias: alias) { res in
                                    switch res {
                                    case .success:
                                        peerPub = ""; alias = ""; errorText = ""; showNewDirect = false
                                    case .failure(let err):
                                        errorText = err.localizedDescription
                                    }
                                }
                            }
                        }
                    }
                }
            }
            .sheet(isPresented: $showNewGroup) {
                NavigationStack {
                    Form {
                        TextField("Group Name", text: $groupTitle)
                        TextField("Member PubKeys (comma-separated)", text: $groupMembers)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                        if !errorText.isEmpty {
                            Text(errorText).foregroundStyle(.red).font(.caption)
                        }
                    }
                    .navigationTitle("New E2EE Group")
                    .toolbar {
                        ToolbarItem(placement: .cancellationAction) {
                            Button("Cancel") { showNewGroup = false }
                        }
                        ToolbarItem(placement: .confirmationAction) {
                            Button("Create") {
                                repo.createGroupChat(title: groupTitle, membersCSV: groupMembers) { res in
                                    switch res {
                                    case .success:
                                        groupTitle = ""; groupMembers = ""; errorText = ""; showNewGroup = false
                                    case .failure(let err):
                                        errorText = err.localizedDescription
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

struct ChatThreadView: View {
    @EnvironmentObject var repo: MessengerRepository
    let chat: ChatItem

    @State private var messages: [MessageItem] = []
    @State private var draft = ""
    @State private var errorMsg = ""
    @State private var showFileImporter = false

    private var peerWalletAddr: String {
        guard chat.kind == "direct", let pub = chat.peerPub else { return "" }
        return repo.contacts.first(where: { $0.pubkey.caseInsensitiveCompare(pub) == .orderedSame })?.walletAddr ?? ""
    }

    var body: some View {
        VStack(spacing: 0) {
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(spacing: 8) {
                        if messages.isEmpty {
                            Text("End-to-end encrypted via secp256k1 ECDH + XChaCha20-Poly1305.")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .padding(.top, 32)
                        }
                        ForEach(messages) { msg in
                            bubbleView(msg)
                                .id(msg.id)
                        }
                    }
                    .padding(12)
                }
                .onChange(of: messages.count) { _ in
                    if let last = messages.last {
                        withAnimation { proxy.scrollTo(last.id, anchor: .bottom) }
                    }
                }
            }

            if !errorMsg.isEmpty {
                Text(errorMsg)
                    .font(.caption)
                    .foregroundStyle(.red)
                    .padding(.horizontal, 12)
            }

            Divider()
            HStack(spacing: 8) {
                Button {
                    showFileImporter = true
                } label: {
                    Image(systemName: "paperclip")
                        .font(.title3)
                }
                TextField("Encrypted message...", text: $draft)
                    .textFieldStyle(.roundedBorder)
                Button("Send") {
                    let body = draft.trimmingCharacters(in: .whitespacesAndNewlines)
                    guard !body.isEmpty else { return }
                    draft = ""
                    repo.sendText(chatId: chat.chatId, text: body) { res in
                        switch res {
                        case .success(let list):
                            messages = list
                            errorMsg = ""
                        case .failure(let err):
                            errorMsg = err.localizedDescription
                        }
                    }
                }
                .buttonStyle(.borderedProminent)
            }
            .padding(10)
            .background(MessengerTheme.surface)
        }
        .background(MessengerTheme.bg)
        .navigationTitle(chat.title.isEmpty ? MessengerTheme.shortHex(chat.peerPub ?? "") : chat.title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItemGroup(placement: .topBarTrailing) {
                if !peerWalletAddr.isEmpty {
                    Button("Pay") {
                        repo.openWalletPay(to: peerWalletAddr, memo: "From Messenger")
                    }
                    .foregroundStyle(MessengerTheme.success)
                }
                Button {
                    repo.syncRelays { _, _ in
                        repo.loadMessages(chatId: chat.chatId) { messages = $0 }
                    }
                } label: {
                    Image(systemName: "arrow.triangle.2.circlepath")
                }
            }
        }
        .onAppear {
            repo.loadMessages(chatId: chat.chatId) { messages = $0 }
        }
        .fileImporter(isPresented: $showFileImporter, allowedContentTypes: [.data]) { result in
            switch result {
            case .success(let url):
                let scoped = url.startAccessingSecurityScopedResource()
                defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                do {
                    if let sz = try url.resourceValues(forKeys: [.fileSizeKey]).fileSize,
                       sz > MessengerRepository.maxAttachmentBytes {
                        errorMsg = "File exceeds 1 MiB attachment limit"
                        return
                    }
                    let fh = try FileHandle(forReadingFrom: url)
                    defer { try? fh.close() }
                    let data = try fh.read(upToCount: MessengerRepository.maxAttachmentBytes + 1) ?? Data()
                    if data.count > MessengerRepository.maxAttachmentBytes {
                        errorMsg = "File exceeds 1 MiB attachment limit"
                        return
                    }
                    repo.sendAttachment(chatId: chat.chatId, filename: url.lastPathComponent, mimeType: "application/octet-stream", data: data) { res in
                        switch res {
                        case .success(let list): messages = list; errorMsg = ""
                        case .failure(let err): errorMsg = err.localizedDescription
                        }
                    }
                } catch {
                    errorMsg = "Read failed: \(error.localizedDescription)"
                }
            case .failure(let err):
                errorMsg = err.localizedDescription
            }
        }
    }

    @ViewBuilder
    private func bubbleView(_ m: MessageItem) -> some View {
        let isOut = m.direction == "out"
        HStack {
            if isOut { Spacer(minLength: 44) }
            VStack(alignment: .leading, spacing: 4) {
                if !isOut && chat.kind == "group" {
                    Text(MessengerTheme.shortHex(m.senderPub, keep: 6))
                        .font(.caption2.monospaced())
                        .foregroundStyle(MessengerTheme.accent)
                }
                if let att = m.attachmentName, !att.isEmpty {
                    Label(att, systemImage: "doc.fill")
                        .font(.caption.bold())
                        .foregroundStyle(MessengerTheme.accent)
                }
                if !m.body.isEmpty {
                    Text(m.body)
                        .font(.body)
                        .foregroundStyle(.white)
                }
                HStack(spacing: 4) {
                    Spacer()
                    Text(MessengerTheme.formatTime(m.createdAt))
                    if isOut && !m.status.isEmpty {
                        Text("• \(m.status)")
                    }
                }
                .font(.caption2)
                .foregroundStyle(.secondary)
            }
            .padding(10)
            .background(isOut ? MessengerTheme.bubbleOut : MessengerTheme.bubbleIn)
            .clipShape(RoundedRectangle(cornerRadius: 12))
            if !isOut { Spacer(minLength: 44) }
        }
    }
}
