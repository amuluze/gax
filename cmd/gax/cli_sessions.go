package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func runSessions(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法: gax sessions list|show|resolve-job ...")
		return exitBadInput
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		fs := flag.NewFlagSet("sessions list", flag.ContinueOnError)
		var dataDir, modelsFile, cwdFilter string
		var includeArchived bool
		fs.StringVar(&dataDir, "data-dir", envOr("GAX_DATA_DIR"), "")
		fs.StringVar(&modelsFile, "models-file", envOr("GAX_MODELS_FILE"), "")
		fs.StringVar(&cwdFilter, "cwd", "", "")
		fs.BoolVar(&includeArchived, "include-archived", false, "")
		if !parseFlagSet(fs, rest, stderr) {
			return exitBadInput
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := sdk.New(ctx, sdk.Options{DataDir: dataDir, ModelsFile: modelsFile})
		if err != nil {
			fmt.Fprintf(stderr, "Runtime 初始化失败: %v\n", err)
			return exitBadInput
		}
		defer r.Close(context.Background())
		// Only Runtime.List — no journal open, no lease, no credentials needed.
		rows, err := r.List(ctx, sdk.SessionFilter{CWD: cwdFilter, IncludeArchived: includeArchived})
		if err != nil {
			fmt.Fprintf(stderr, "列出会话失败: %v\n", err)
			return exitBadInput
		}
		for _, row := range rows {
			fmt.Fprintf(stdout, "%s\tarchived=%v\tentries=%d\tCWD=%s\tTitle=%s\n", row.ID, row.Archived, row.EntryCount, row.CWD, row.Title)
		}
		return exitOK

	case "show":
		fs := flag.NewFlagSet("sessions show", flag.ContinueOnError)
		var dataDir, modelsFile string
		fs.StringVar(&dataDir, "data-dir", envOr("GAX_DATA_DIR"), "")
		fs.StringVar(&modelsFile, "models-file", envOr("GAX_MODELS_FILE"), "")
		if !parseFlagSet(fs, rest, stderr) {
			return exitBadInput
		}
		if fs.NArg() != 1 || fs.Arg(0) == "" {
			fmt.Fprintln(stderr, "用法: gax sessions show <session-id>")
			return exitBadInput
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := sdk.New(ctx, sdk.Options{DataDir: dataDir, ModelsFile: modelsFile})
		if err != nil {
			fmt.Fprintf(stderr, "Runtime 初始化失败: %v\n", err)
			return exitBadInput
		}
		defer r.Close(context.Background())
		// ReadOnly open needs no CWD match and never executes tools/shell/repairs.
		s, err := r.Open(ctx, sdk.OpenOptions{Resume: message.SessionID(fs.Arg(0)), ReadOnly: true})
		if err != nil {
			fmt.Fprintf(stderr, "只读打开会话失败: %v\n", err)
			return exitBadInput
		}
		defer s.Close(context.Background())
		snap, err := s.Observer().Snapshot(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "读取快照失败: %v\n", err)
			return exitBadInput
		}
		fmt.Fprintf(stdout, "Session: %s\nCWD: %s\nReadOnly: %v\nState: %s\n", s.ID(), snap.CWD, snap.ReadOnly, snap.State)
		token := ""
		for {
			page, err := s.Observer().HistoryPage(ctx, token, 100)
			if err != nil {
				fmt.Fprintf(stderr, "读取历史失败: %v\n", err)
				return exitTaskFail
			}
			for _, it := range page.Entries {
				writeShowItem(stdout, it)
			}
			if page.Next == "" {
				break
			}
			token = page.Next
		}
		jobs, err := s.Jobs().List(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "读取作业失败: %v\n", err)
			return exitTaskFail
		}
		fmt.Fprintln(stdout, "--- Jobs ---")
		for _, j := range jobs {
			fmt.Fprintf(stdout, "%s state=%s service=%v needsReview=%v\n", j.ID, j.State, j.Service, j.NeedsReview)
		}
		return exitOK

	case "resolve-job":
		fs := flag.NewFlagSet("sessions resolve-job", flag.ContinueOnError)
		var dataDir, modelsFile string
		fs.StringVar(&dataDir, "data-dir", envOr("GAX_DATA_DIR"), "")
		fs.StringVar(&modelsFile, "models-file", envOr("GAX_MODELS_FILE"), "")
		if !parseFlagSet(fs, rest, stderr) {
			return exitBadInput
		}
		if fs.NArg() != 3 || strings.TrimSpace(fs.Arg(2)) == "" {
			fmt.Fprintln(stderr, "用法: gax sessions resolve-job <session-id> <job-id> <非空说明>")
			return exitBadInput
		}
		sid := message.SessionID(fs.Arg(0))
		jid := message.JobID(fs.Arg(1))
		note := fs.Arg(2)
		fmt.Fprintf(stderr, "即将人工核实会话 %s 的未知作业 %s（只写 resolved 记录，不发 OS 信号）。\n说明：%s\n输入 yes 确认执行：\n", sid, jid, note)
		sc := bufio.NewScanner(stdin)
		confirmed := false
		if sc.Scan() {
			confirmed = strings.TrimSpace(sc.Text()) == "yes"
		}
		if !confirmed {
			fmt.Fprintln(stderr, "未确认（非交互或回答非 yes），未做任何修改。")
			return exitBadInput
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := sdk.New(ctx, sdk.Options{DataDir: dataDir, ModelsFile: modelsFile})
		if err != nil {
			fmt.Fprintf(stderr, "Runtime 初始化失败: %v\n", err)
			return exitBadInput
		}
		defer r.Close(context.Background())
		if err := r.ResolveUnknown(ctx, sid, jid, note); err != nil {
			fmt.Fprintf(stderr, "离线核实失败: %v\n", err)
			return exitBadInput
		}
		fmt.Fprintf(stdout, "已核实会话 %s 作业 %s（说明：%s）。\n", sid, jid, note)
		return exitOK
	}
	fmt.Fprintf(stderr, "未知 sessions 子命令 %q\n", sub)
	return exitBadInput
}

func writeShowItem(w io.Writer, it session.HistoryItem) {
	// Never print Opaque raw bytes, rawBlob secrets or auth fields.
	role := ""
	var textParts []string
	if it.Message != nil {
		role = it.Message.Role
		for _, p := range it.Message.Parts {
			switch v := p.(type) {
			case message.Text:
				textParts = append(textParts, string(v))
			case message.Call:
				textParts = append(textParts, fmt.Sprintf("[call name=%s args=%s]", v.Name, v.Arguments))
			case message.Result:
				textParts = append(textParts, fmt.Sprintf("[result for=%s status=%s text=%s]", v.For, v.Status, v.Text))
			}
			// message.Opaque deliberately skipped.
		}
	}
	line := strings.Join(textParts, " ")
	if line == "" {
		line = it.Summary
	}
	fmt.Fprintf(w, "%s type=%s role=%s adv=%v %s\n", it.ID, it.Type, role, it.Advance, strings.ReplaceAll(line, "\n", " "))
}
