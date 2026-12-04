# cmd-stopper アーキテクチャ・処理フロー図

このドキュメントは、`cmd-stopper` の全体アーキテクチャ、処理フロー、および UNIX ドメインソケットを用いたプロセス間通信（IPC）の仕組みを視覚化したものです。

---

## 1. 全体構成（1バイナリ・2モード構成）

1つの実行ファイル（`cmd-stopper`）が、コマンドライン引数によって **「デーモン（裏方）モード」** と **「クライアント（表窓口）モード」** の2つの役割に分かれて動作します。

```mermaid
flowchart LR
    subgraph Terminal["ターミナル (Bash)"]
        Hook["hook.sh"] -->|"① Enter押下時に起動"| Client["cmd-stopper (クライアント)"]
    end
    subgraph Background["バックグラウンド常駐"]
        Daemon["cmd-stopper --daemon"]
    end
    Client <-->|"② UNIXドメインソケット通信\n(~/.config/cmd-stopper/daemon.sock)\n親フォルダ 0700 / ソケット 0600"| Daemon
    Daemon <-->|"③ HTTPS接続を維持 (Keep-Alive)\n0.1〜0.2秒台で高速判定"| Jev["Jev API"]
```

---

## 2. `main.go` の全体分岐フローチャート

渡された引数（`os.Args[1]`）が `"--daemon"` か、通常のコマンド文字列（例：`"rm test.txt"`）かによって、最初に処理の道筋が2つに分かれます。

```mermaid
flowchart TD
    Start["プログラム起動: main()"] --> CheckArg{"引数 os.Args[1] は何か？"}

    %% 左側：デーモンモード（裏方としてずっと常駐）
    CheckArg -->|"'--daemon' の場合"| RunDaemon["RunDaemon() を起動（裏方モード）"]
    RunDaemon --> Mkdir["親フォルダを権限 0700 で作成・古いソケット削除"]
    Mkdir --> Listen["net.Listen でソケット開設 ＆ 権限 0600 にロック"]
    Listen --> Accept["listener.Accept() で接続待機（制限時間 3秒）"]
    Accept --> DecodeCtx["Decode(&ctx) でクライアントから状況を受信"]
    DecodeCtx --> DaemonJev["BuildRequest(ctx) → CallJev(req)\nHTTPS通信 ＆ HTTP 200 OK 検証"]
    DaemonJev --> EncodeRes["成功時のみ Encode(res) で判定結果を返送"]
    EncodeRes --> CloseConn["conn.Close() で接続を閉じる"]
    CloseConn -->|"無限ループで次の接続待ちへ"| Accept

    %% 右側：クライアントモード（Enterを押したときの表窓口）
    CheckArg -->|"通常のコマンド文字列の場合"| SafeCheck{"IsSafeCommand(cmd)\n安全な基本コマンド？"}
    SafeCheck -->|"Yes (ls, cd 等)"| Exit0["os.Exit(0) で即通過"]
    SafeCheck -->|"No"| Collect["CollectContext(cmd)\n現在地とGit状態を収集"]
    Collect --> TryDaemon["CallDaemon(ctx)\n裏のデーモンにソケットで依頼\n(接続上限 200ms / 通信上限 2.5s)"]
    TryDaemon --> DaemonOK{"デーモンから返答が来た？\n(err == nil)"}

    DaemonOK -->|"Yes (高速ルート！)"| Judge["スコア判定 ＆ 理由メッセージ取得"]
    DaemonOK -->|"No (デーモン停止中など)"| Fallback["フォールバック（安全策）\n直接 BuildRequest → CallJev を実行"]
    Fallback --> FallbackOK{"直接API通信は成功？\n(err == nil)"}

    FallbackOK -->|"Yes"| Judge
    FallbackOK -->|"No (オフライン・APIエラー等)"| FailClosed["エラー表示 ＆ os.Exit(1)\n確認モードへ倒す (Fail-closed)"]

    Judge --> ExitCode["警告表示 ＆ os.Exit(0 / 1 / 2) で hook.sh へ返す"]
```

---

## 3. クライアントとデーモンの通信シーケンス図（時系列）

ターミナルで `Enter` を押した瞬間に、**クライアント（`CallDaemon`）** と **常駐デーモン（`RunDaemon`）** がソケット（`conn`）を通じてどのようにデータのキャッチボールを行うかを示します。

```mermaid
sequenceDiagram
    participant Hook as hook.sh (ターミナル)
    participant Client as クライアント (CallDaemon)
    participant Daemon as 常駐デーモン (RunDaemon)
    participant Jev as Jev API

    Note over Daemon,Jev: 裏で常駐（HTTPS Keep-Alive 接続を維持）
    Hook->>Client: ① Enter押下！ cmd-stopper "rm test.txt" を起動
    Note over Client: ② CollectContext で現在地・Git収集 (ctx)
    Client->>Daemon: ③ DialTimeout(200ms) ＆ Encode(ctx) で送信
    Note over Daemon: ④ Accept ＆ Decode(&ctx) で受信
    Daemon->>Jev: ⑤ CallJev (繋ぎっぱなしの高速回線で質問)
    Jev-->>Daemon: ⑥ HTTP 200 OK ＆ 判定結果 (res)
    Daemon-->>Client: ⑦ Encode(res) で返送 ＆ conn.Close()
    Note over Client: ⑧ Decode(&res) で結果を受信
    Client-->>Hook: ⑨ 警告メッセージ出力 ＆ 終了コード (0/1/2)
```

---

## 4. `CallDaemon` と `RunDaemon` の対応表（鏡合わせの構造）

| ステップ | クライアント側（`CallDaemon`） | デーモン側（`RunDaemon`） |
| :--- | :--- | :--- |
| **1. 回線を繋ぐ** | `net.DialTimeout("unix", sockPath, 200ms)` | `listener.Accept()`（ソケット権限 `0600`） |
| **2. タイムアウト設定** | `conn.SetDeadline(2.5秒)` | `conn.SetDeadline(3秒)` |
| **3. `ctx` の受け渡し** | `json.NewEncoder(conn).Encode(ctx)`（**投げる**） | `json.NewDecoder(conn).Decode(&ctx)`（**受ける**） |
| **4. Jev API 通信** | （デーモンに任せて待機 / 失敗時は直接 `CallJev`） | `BuildRequest(ctx)` → `CallJev(req)`（HTTP `200` 検証） |
| **5. `res` の受け渡し** | `json.NewDecoder(conn).Decode(&res)`（**受ける**） | `json.NewEncoder(conn).Encode(res)`（**投げる**） |
| **6. 回線を閉じる** | `defer conn.Close()` | `conn.Close()` |
