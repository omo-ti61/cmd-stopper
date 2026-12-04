package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type CommandContext struct {
	Command        string `json:"command"`         //入力されたコマンド文字列
	Cwd            string `json:"cwd"`             //カレントディレクトリ
	InGitRepo      bool   `json:"in_git_repo"`     //現在地が Git 管理下かどうか
	GitBranch      string `json:"git_branch"`      //現在のブランチ名
	HasUncommitted bool   `json:"has_uncommitted"` //未コミットの変更があるか
}

type ScoreQuestion struct {
	Type         string   `json:"type"`
	Instructions string   `json:"instructions"`
	Criteria     []string `json:"criteria"`
}

type ChoiceQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria"`
}

type Questions struct {
	RiskLevel  ScoreQuestion  `json:"risk_level"`
	RiskReason ChoiceQuestion `json:"risk_reason"`
}

type JevRequest struct {
	Model     string         `json:"model"`
	State     CommandContext `json:"state"`
	Questions Questions      `json:"questions"`
}

type ScoreAnswer struct {
	Score float64 `json:"score"`
}

type ChoiceAnswer struct {
	Choice string `json:"choice"`
}

type Answers struct {
	RiskLevel  ScoreAnswer  `json:"risk_level"`
	RiskReason ChoiceAnswer `json:"risk_reason"`
}

type JevResponse struct {
	Answers Answers `json:"answers"`
}

func BuildRequest(ctx CommandContext) JevRequest {
	riskLevel := ScoreQuestion{
		Type: "score",
		Instructions: "Evaluate the risk of executing `command` in `cwd` given " +
			"the git state (`in_git_repo`, `git_branch`, `has_uncommitted`).",
		Criteria: []string{
			"Safe read-only or everyday operation with no risk of data loss",
			"Potentially destructive operation that deletes/overwrites files or discards uncommitted git changes",
			"Catastrophic and irreversible operation such as deleting root/home directories or breaking the OS",
		},
	}

	riskReason := ChoiceQuestion{
		Type:         "choice",
		Instructions: "If executing `command` carries any risk, select the primary risk category.",
		Criteria: map[string]string{
			"none":          "Safe operation with no notable risk",
			"file_loss":     "Deleting, moving, or overwriting files or directories",
			"git_loss":      "Discarding uncommitted git changes or rewriting history",
			"system_damage": "Damaging OS files, permissions, or system settings",
			"external_exec": "Executing untrusted remote scripts or sending data externally",
			"other_risk":    "Other potential operational risk",
		},
	}

	return JevRequest{
		Model:     "jev-latest",
		State:     ctx,
		Questions: Questions{RiskLevel: riskLevel, RiskReason: riskReason},
	}
}

var httpClient = &http.Client{Timeout: 2 * time.Second}

func CallJev(req JevRequest) (JevResponse, error) {
	apikey := os.Getenv("TYPESAFE_API_KEY")
	if apikey == "" {
		return JevResponse{}, fmt.Errorf("APIkey is not found")
	}
	jsonBytes, _ := json.Marshal(req)

	httpReq, err := http.NewRequest("POST", "https://api.typesafe.ai/v1/systemone", bytes.NewReader(jsonBytes))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apikey)

	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return JevResponse{}, err
	}

	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return JevResponse{}, fmt.Errorf("status error: %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return JevResponse{}, err
	}
	var JevResp JevResponse
	err = json.Unmarshal(body, &JevResp)

	return JevResp, err
}

func GetSocketPath() string {
	home := os.Getenv("HOME")
	return home + "/.config/cmd-stopper/daemon.sock"
}

func RunDaemon() {
	sockPath := GetSocketPath()
	os.MkdirAll(filepath.Dir(sockPath), 0700)
	os.Remove(sockPath)

	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		return
	}
	defer listener.Close()
	os.Chmod(sockPath, 0600)

	for {
		conn, err := listener.Accept()
		if err != nil {
			continue
		}
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		var ctx CommandContext
		if err := json.NewDecoder(conn).Decode(&ctx); err == nil {
			req := BuildRequest(ctx)
			res, err := CallJev(req)
			if err == nil {
				json.NewEncoder(conn).Encode(res)
			}
		}
		conn.Close()
	}
}

func CallDaemon(ctx CommandContext) (JevResponse, error) {
	conn, err := net.DialTimeout("unix", GetSocketPath(), 200*time.Millisecond)
	if err != nil {
		return JevResponse{}, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2500 * time.Millisecond))

	if err := json.NewEncoder(conn).Encode(ctx); err != nil {
		return JevResponse{}, err
	}
	var res JevResponse
	err = json.NewDecoder(conn).Decode(&res)
	return res, err
}

func CollectContext(cmd string) CommandContext {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}

	ctx := CommandContext{Command: cmd, Cwd: cwd}
	out, err := exec.Command("git", "status", "--porcelain", "-b").Output()
	if err == nil {
		ctx.InGitRepo = true

		trimmed := strings.TrimSpace(string(out))
		lines := strings.Split(trimmed, "\n")

		headerless := strings.TrimPrefix(lines[0], "## ")
		branchName, _, _ := strings.Cut(headerless, "...")
		ctx.GitBranch = branchName

		if len(lines) >= 2 {
			ctx.HasUncommitted = true
		}
	}

	return ctx
}

var allowedCommands = map[string]bool{
	"cd": true, "ls": true, "pwd": true, "clear": true, "cat": true, "man": true,
}

var reasonMessagesJP = map[string]string{
	"none":          "注意が必要な操作の可能性があります",
	"file_loss":     "ファイルやディレクトリが削除・上書きされる可能性があります",
	"git_loss":      "未コミットのGit変更や履歴が失われる可能性があります",
	"system_damage": "OSやシステム設定・権限を破壊する危険があります",
	"external_exec": "外部スクリプトの実行やデータ送信のリスクがあります",
	"other_risk":    "誤操作やデータ破損のリスクがあります",
}

func IsSafeCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return true
	}
	if strings.ContainsAny(trimmed, "|&;><`$()\n\r") {
		return false
	}
	words := strings.Fields(trimmed)
	return allowedCommands[words[0]]
}

func main() {
	if len(os.Args) < 2 {
		os.Exit(0)
	}

	cmd := os.Args[1]
	if cmd == "--daemon" {
		RunDaemon()
		return
	}

	if IsSafeCommand(cmd) {
		os.Exit(0)
	}

	ctx := CollectContext(cmd)
	res, err := CallDaemon(ctx)

	if err != nil {
		req := BuildRequest(ctx)
		res, err = CallJev(req)
		if err != nil {
			fmt.Printf("[cmd-stopper] API通信エラーのため確認を行います\n")
			os.Exit(1)
		}
	}
	score := res.Answers.RiskLevel.Score
	reason := res.Answers.RiskReason.Choice
	msg, ok := reasonMessagesJP[reason]
	if !ok {
		msg = reasonMessagesJP["other_risk"]
	}
	if score >= 1.5 {
		fmt.Printf("[cmd-stopper] 警告(危険度 %.2f): %s\n", score, msg)
		os.Exit(2)
	} else if score >= 0.5 {
		fmt.Printf("[cmd-stopper] 警告(危険度 %.2f): %s\n", score, msg)
		os.Exit(1)
	} else {
		os.Exit(0)
	}
}
