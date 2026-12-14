package monitorlogs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The unit comes from the kernel, never a URL parameter or an operator-supplied command.
type JournalProvider struct{}

func (JournalProvider) Driver() Driver { return DriverJournald }

const journalHint = "仅查询当前服务最近 2000 条标准输出，最多 4 MiB。历史保留由 journald 管理。"

func (JournalProvider) Config() ConfigView {
	return ConfigView{Driver: DriverJournald, Capabilities: Capabilities{SupportsTraceQuery: true, SupportsJobQuery: true, SupportsPolicyQuery: true, HistoryLimited: true, LimitationNote: journalHint}}
}

var serviceUnit = regexp.MustCompile(`^[a-zA-Z0-9_@.:-]+\.service$`)

func currentService(cgroup string) (string, error) {
	for _, line := range strings.Split(cgroup, "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) != 3 || (fields[1] != "" && fields[1] != "name=systemd") {
			continue
		}
		parts := strings.Split(strings.TrimSpace(fields[2]), "/")
		unit := parts[len(parts)-1]
		if len(parts) >= 3 && parts[1] != "user.slice" && serviceUnit.MatchString(unit) {
			return unit, nil
		}
	}
	return "", errors.New("journald 需要 PowerX 由 systemd 系统服务运行")
}

var journalSlots = make(chan struct{}, 2)

func (JournalProvider) Query(req QueryRequest) (QueryResult, error) {
	select {
	case journalSlots <- struct{}{}:
		defer func() { <-journalSlots }()
	default:
		return QueryResult{}, errors.New("journald 查询繁忙，请稍后重试")
	}
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return QueryResult{}, errors.New("无法识别当前 systemd 服务")
	}
	unit, err := currentService(string(raw))
	if err != nil {
		return QueryResult{}, err
	}
	args := []string{"--no-pager", "--quiet", "--reverse", "--lines=2000", "--output=json", "--output-fields=MESSAGE,__REALTIME_TIMESTAMP", "_SYSTEMD_UNIT=" + unit, "_TRANSPORT=stdout", "_UID=" + strconv.Itoa(os.Getuid())}
	if req.From != nil {
		args = append(args, fmt.Sprintf("--since=@%d", req.From.Unix()))
	}
	if req.To != nil {
		args = append(args, fmt.Sprintf("--until=@%d", req.To.Unix()+1))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/journalctl", args...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return QueryResult{}, err
	}
	if err = cmd.Start(); err != nil {
		return QueryResult{}, errors.New("无法启动 journalctl，请检查安装与权限")
	}
	res, limited, err := readJournal(pipe, req)
	if limited || err != nil {
		cancel()
	}
	wait := cmd.Wait()
	if err != nil {
		return QueryResult{}, err
	}
	if wait != nil && !limited {
		return QueryResult{}, errors.New("journalctl 查询失败或超时，请检查服务读取权限")
	}
	return res, nil
}

func readJournal(r io.Reader, req QueryRequest) (QueryResult, bool, error) {
	lr := &io.LimitedReader{R: r, N: 4 << 20}
	scan := bufio.NewScanner(lr)
	scan.Buffer(make([]byte, 16384), 1<<20)
	entries := make([]Entry, 0, 128)
	skipped := 0
	for scan.Scan() {
		var row struct {
			Message   string `json:"MESSAGE"`
			Timestamp string `json:"__REALTIME_TIMESTAMP"`
		}
		if json.Unmarshal(scan.Bytes(), &row) != nil || row.Message == "" {
			skipped++
			continue
		}
		micros, err := strconv.ParseInt(row.Timestamp, 10, 64)
		if err != nil {
			skipped++
			continue
		}
		entry := parseLineToEntry(row.Message)
		entry.Timestamp = time.UnixMicro(micros).UTC()
		entries = append(entries, entry)
	}
	if scan.Err() != nil {
		return QueryResult{}, false, errors.New("读取 journald 输出失败")
	}
	page, total := paginate(applyFilters(entries, req), req.Page, req.PageSize)
	hint := journalHint
	if skipped > 0 {
		hint += fmt.Sprintf(" 跳过 %d 条无法解析的记录。", skipped)
	}
	if len(entries) == 0 {
		hint += " 未读到记录，请检查时间范围、标准输出和 journal 读取权限。"
	}
	return QueryResult{Items: page, Total: total, Meta: QueryMeta{Driver: DriverJournald, Degraded: true, Hint: hint}}, lr.N == 0, nil
}
