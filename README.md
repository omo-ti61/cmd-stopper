# cmd-stopper

Bash でコマンドを入力して `Enter` を押した瞬間に、TypeSafe の System One モデル（**Jev**）を用いて「現在の作業環境でそのコマンドを実行して安全か？」を **0.1〜0.2 秒台** でリアルタイム判定し、危険な操作を実行前にブロック・確認する CLI 安全装置です。

Go（標準ライブラリのみ）と Bash スクリプトで構成されています。

---

## 主な特徴

- **実行前インターセプト（Readline 層フック）**
  Bash の `bind -x` を使ってコマンド実行直前に割り込み、入力行全体を検査します。
- **作業コンテキストを踏まえた AI 判定**
  単なる文字列一致ではなく、コマンド文字列に加えて **カレントディレクトリ**・**Git 管理下か**・**現在のブランチ名**・**未コミット変更の有無** を収集して Jev API に送信し、文脈に応じて 3 段階で判定します。
- **高速バイパス ＆ 常駐デーモンによる超低遅延**
  - 空打ちや複合記号を含まない安全な基本コマンド（`cd`, `ls`, `pwd`, `clear`, `cat`, `man`）は API 通信なしで即座に通過します。
  - UNIX ドメインソケット（`~/.config/cmd-stopper/daemon.sock`）で待機する常駐デーモンが HTTPS 接続（Keep-Alive）を維持することで、毎回の TLS ハンドシェイクを省略します。
- **安全重視の設計（BYOK & Fail-closed）**
  - API キーは利用者各自のものを使用します（リポジトリ外に権限 `600` で保管）。
  - 万が一デーモンが停止していても直接 API 通信へフォールバックし、オフラインや API エラー（HTTP 200 以外を含む）時は素通りさせず確認プロンプトへ倒します（Fail-closed）。

---

## 動作イメージ

判定スコア（`0.00`〜`2.00`）に応じて、以下の 3 段階で制御します。

| 危険度スコア | 終了コード | 挙動 | コマンド例 |
| :--- | :---: | :--- | :--- |
| `0.50` 未満 | `0` | そのまま実行 | `echo hello`, `git status` |
| `0.50` 以上 `1.50` 未満 | `1` | 警告表示 ＋ `Are you sure? (y/N):`（小文字 `y` のみ実行許可） | `rm test.txt`, `git reset --hard` |
| `1.50` 以上 | `2` | 警告表示 ＋ `Forced Block!`（入力をクリアして強制キャンセル） | `rm -rf /` |

```text
# 注意コマンドの例（y/N 確認）
$ rm test.txt
[cmd-stopper] 警告(危険度 1.00): ファイルやディレクトリが削除・上書きされる可能性があります
Are you sure? (y/N): n
Blocked!

# 破滅的コマンドの例（強制ブロック）
$ rm -rf /
[cmd-stopper] 警告(危険度 2.00): OSやシステム設定・権限を破壊する危険があります
Forced Block!
```

---

## 動作環境

- **OS**: Linux / WSL2（Ubuntu 等）
- **シェル**: Bash（対話モード / Readline 有効環境）※Zsh / Fish は非対応
- **ビルド環境**: Go（外部依存ライブラリなし・標準ライブラリのみでビルド可能）
- **その他**: Git（Git コンテキスト収集用）、[TypeSafe](https://typesafe.ai/) の API キー

---

## セットアップ手順

### 1. リポジトリの取得とビルド

```bash
git clone https://github.com/omo-ti61/cmd-stopper.git
cd cmd-stopper
go build -o cmd-stopper main.go
```

### 2. TypeSafe API キーの設定

コマンド履歴（`~/.bash_history`）や画面に API キーを残さず、安全な権限（ディレクトリ `700` / ファイル `600`）で設定ファイルを作成します。

```bash
mkdir -p ~/.config/cmd-stopper && chmod 700 ~/.config/cmd-stopper
read -r -s -p "API Key: " key && printf '\nexport TYPESAFE_API_KEY="%s"\n' "$key" | tail -n 1 > ~/.config/cmd-stopper/env && unset key && chmod 600 ~/.config/cmd-stopper/env && echo "Saved!"
```

（※直接 `export TYPESAFE_API_KEY="your_api_key"` として環境変数に設定して使うことも可能です）

### 3. Bash フックの有効化

```bash
source /path/to/cmd-stopper/hook.sh
```

`source hook.sh` を実行すると、以下が自動で行われます：
1. `~/.config/cmd-stopper/env` が存在すれば環境変数を読み込む
2. 常駐デーモン（`cmd-stopper --daemon`）が未起動ならバックグラウンドで 1 つだけ起動する
3. `Enter` キー（`\C-m` / `\C-j`）に判定フックを登録する

#### ターミナル起動時に自動で有効化したい場合
`~/.bashrc` の末尾に以下を追記してください。

```bash
source /path/to/cmd-stopper/hook.sh
```

#### 常駐デーモンを停止したい場合
```bash
pkill -f "cmd-stopper --daemon"
```

---

## アーキテクチャとパフォーマンス

### 仕組みの詳細

1 バイナリ・2 モード構成（クライアント / デーモン）で動作します。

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

詳細な分岐フローチャート・シーケンス図は **[ARCHITECTURE.md](./ARCHITECTURE.md)** を参照してください。


### レイテンシ実測（WSL2 / Ubuntu 環境）
`time ./cmd-stopper "rm test.txt"` を連続実行した実測値です。デーモンによる HTTPS Keep-Alive 再利用により、2 回目以降は **0.1 秒台** まで短縮されます。

| 実行回数 | 実経過時間 (`real`) | 備考 |
| :--- | :---: | :--- |
| 1 回目 | `0.492s` | 初回の TCP / TLS ハンドシェイク ＋ Jev 推論 |
| 2 回目 | **`0.182s`** | デーモンが維持している HTTPS 接続を再利用 |
| 3 回目 | `0.288s` | 引き続き接続を再利用（クライアント CPU 時間 7ms） |

---

## 注意事項・免責事項

- **送信されるデータについて**: バイパス対象外のコマンドを実行する際、入力されたコマンド文字列・カレントディレクトリパス・Git 状態（管理下か・ブランチ名・未コミット変更の有無）が判定のため TypeSafe API（`https://api.typesafe.ai/v1/systemone`）へ送信されます。コマンド引数にパスワードや秘密鍵を直接書く運用は避けてください。
- **AI 判定の限界**: AI によるリスク判定は 100% 正確であることを保証しません。重要なコマンドを実行する際は、必ずご自身の目で内容を確認してください。
- **免責**: 本ソフトウェアの利用によって生じたいかなる損害についても、作者は一切の責任を負いません（詳細は [LICENSE](./LICENSE) を参照してください）。

---

## ライセンス

[MIT License](./LICENSE)
