package gateway

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/store"
)

// usageReportTimeout bounds the store reads behind the usage report and export.
const usageReportTimeout = 10 * time.Second

// usageReportRow is one aggregated line of the monthly usage report:
// 账号 × 来源 × 功能 × 厂商 × 模型.
type usageReportRow struct {
	Account          string `json:"account"`
	Provider         string `json:"provider"`
	Vendor           string `json:"vendor"`
	Model            string `json:"model"`
	Caller           string `json:"caller"`
	Feature          string `json:"feature"`
	Requests         int    `json:"requests"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TotalTokens      int    `json:"total_tokens"`
	CachedTokens     int    `json:"cached_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

// usageReportTotals sums one month.
type usageReportTotals struct {
	Requests         int `json:"requests"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	CachedTokens     int `json:"cached_tokens"`
}

// usageAccountSummary is one account's slice of the month (个人 / 公司 / 未标注).
type usageAccountSummary struct {
	Account          string  `json:"account"`
	Label            string  `json:"label"`
	Requests         int     `json:"requests"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	CachedTokens     int     `json:"cached_tokens"`
	Share            float64 `json:"share"`
}

// usageReport is the monthly usage proof served by /api/usage/report and
// rendered by /api/usage/export.
type usageReport struct {
	Month       string                `json:"month"`
	GeneratedAt time.Time             `json:"generated_at"`
	Timezone    string                `json:"timezone"`
	Totals      usageReportTotals     `json:"totals"`
	Accounts    []usageAccountSummary `json:"accounts"`
	Conclusion  string                `json:"conclusion"`
	Rows        []usageReportRow      `json:"rows"`
}

// accountOrder fixes how the three account buckets are listed.
var usageAccountOrder = []string{
	"personal", "company", "",
}

func usageAccountLabel(account string) string {
	switch account {
	case "personal":
		return "个人账号"
	case "company":
		return "公司账号"
	case "":
		return "未标注"
	default:
		return account
	}
}

func usageFeatureLabel(feature string) string {
	switch feature {
	case FeatureChat:
		return "对话"
	case FeatureTriage:
		return "研判"
	case FeatureReport:
		return "周报"
	case FeatureAuto:
		return "自动任务"
	case "":
		return "未标注"
	default:
		return feature
	}
}

func usageCallerLabel(caller string) string {
	switch caller {
	case "":
		return "未标注"
	case callerLocal:
		return "本机"
	case callerStatic:
		return "静态 token"
	case callerRemote:
		return "远程"
	default:
		return caller
	}
}

func usageAccountRank(account string) int {
	for i, a := range usageAccountOrder {
		if a == account {
			return i
		}
	}
	return len(usageAccountOrder)
}

// usageShare returns part/total as a rounded one-decimal fraction (0.930 →
// 93.0%). It returns 0 when total is zero.
func usageShare(part, total int) float64 {
	if total <= 0 {
		return 0
	}
	return float64(int(float64(part)/float64(total)*1000+0.5)) / 1000
}

func usagePercent(share float64) string {
	return strconv.FormatFloat(share*100, 'f', 1, 64) + "%"
}

// buildUsageReport aggregates raw/daily usage groups into the monthly report:
// rows merged by account × provider × vendor × model × caller × feature, three
// account buckets always present, and one conclusion sentence.
func buildUsageReport(month string, aggs []store.GatewayUsageAggregate, now time.Time) usageReport {
	merged := map[[6]string]*usageReportRow{}
	for _, agg := range aggs {
		key := [6]string{agg.Account, agg.Provider, agg.Vendor, agg.Model, agg.Caller, agg.Feature}
		row := merged[key]
		if row == nil {
			row = &usageReportRow{
				Account: agg.Account, Provider: agg.Provider, Vendor: agg.Vendor,
				Model: agg.Model, Caller: agg.Caller, Feature: agg.Feature,
			}
			merged[key] = row
		}
		row.Requests += agg.Requests
		row.PromptTokens += agg.PromptTokens
		row.CompletionTokens += agg.CompletionTokens
		row.TotalTokens += agg.TotalTokens
		row.CachedTokens += agg.CachedTokens
		row.CacheWriteTokens += agg.CacheWriteTokens
	}
	rows := make([]usageReportRow, 0, len(merged))
	var totals usageReportTotals
	byAccount := map[string]*usageAccountSummary{}
	for _, row := range merged {
		rows = append(rows, *row)
		totals.Requests += row.Requests
		totals.PromptTokens += row.PromptTokens
		totals.CompletionTokens += row.CompletionTokens
		totals.TotalTokens += row.TotalTokens
		totals.CachedTokens += row.CachedTokens
		acc := byAccount[row.Account]
		if acc == nil {
			acc = &usageAccountSummary{Account: row.Account, Label: usageAccountLabel(row.Account)}
			byAccount[row.Account] = acc
		}
		acc.Requests += row.Requests
		acc.PromptTokens += row.PromptTokens
		acc.CompletionTokens += row.CompletionTokens
		acc.TotalTokens += row.TotalTokens
		acc.CachedTokens += row.CachedTokens
	}
	sort.Slice(rows, func(i, j int) bool {
		ri, rj := usageAccountRank(rows[i].Account), usageAccountRank(rows[j].Account)
		if ri != rj {
			return ri < rj
		}
		if rows[i].TotalTokens != rows[j].TotalTokens {
			return rows[i].TotalTokens > rows[j].TotalTokens
		}
		if rows[i].Caller != rows[j].Caller {
			return rows[i].Caller < rows[j].Caller
		}
		if rows[i].Feature != rows[j].Feature {
			return rows[i].Feature < rows[j].Feature
		}
		if rows[i].Provider != rows[j].Provider {
			return rows[i].Provider < rows[j].Provider
		}
		return rows[i].Model < rows[j].Model
	})

	accounts := make([]usageAccountSummary, 0, len(usageAccountOrder)+1)
	for _, account := range usageAccountOrder {
		if acc := byAccount[account]; acc != nil {
			acc.Share = usageShare(acc.TotalTokens, totals.TotalTokens)
			accounts = append(accounts, *acc)
		} else {
			accounts = append(accounts, usageAccountSummary{
				Account: account, Label: usageAccountLabel(account),
				Share: usageShare(0, totals.TotalTokens),
			})
		}
	}
	// Any unexpected account label (not personal/company/empty) gets its own bucket after the three fixed ones.
	extra := make([]string, 0)
	for account := range byAccount {
		if usageAccountRank(account) == len(usageAccountOrder) {
			extra = append(extra, account)
		}
	}
	sort.Strings(extra)
	for _, account := range extra {
		acc := byAccount[account]
		acc.Share = usageShare(acc.TotalTokens, totals.TotalTokens)
		accounts = append(accounts, *acc)
	}

	tz := time.Local
	return usageReport{
		Month:       month,
		GeneratedAt: now.UTC(),
		Timezone:    tz.String(),
		Totals:      totals,
		Accounts:    accounts,
		Conclusion:  usageConclusion(totals, accounts, rows),
		Rows:        rows,
	}
}

// usageConclusion writes the one-sentence proof: how much of the month ran on
// the personal account, and where the company account's tokens went.
func usageConclusion(totals usageReportTotals, accounts []usageAccountSummary, rows []usageReportRow) string {
	if totals.Requests == 0 {
		return "本月暂无用量记录。"
	}
	shareOf := func(acc usageAccountSummary) float64 {
		if totals.TotalTokens > 0 {
			return acc.Share
		}
		return usageShare(acc.Requests, totals.Requests)
	}
	unit := "tokens"
	if totals.TotalTokens == 0 {
		unit = "请求数"
	}
	accountShare := func(account string) usageAccountSummary {
		for _, acc := range accounts {
			if acc.Account == account {
				return acc
			}
		}
		return usageAccountSummary{Account: account}
	}
	personal := accountShare("personal")
	company := accountShare("company")
	var b strings.Builder
	note := func() string {
		unlabeled := accountShare("")
		if unlabeled.Requests == 0 {
			return ""
		}
		return fmt.Sprintf("未标注占全部 %s 的 %s（0.17.0 之前的历史记录，无来源字段）。", unit, usagePercent(shareOf(unlabeled)))
	}
	fmt.Fprintf(&b, "个人账号占全部 %s 的 %s；", unit, usagePercent(shareOf(personal)))
	companyShare := shareOf(company)
	if company.TotalTokens == 0 && company.Requests == 0 {
		b.WriteString("公司账号本月无用量。")
		b.WriteString(note())
		return b.String()
	}
	fmt.Fprintf(&b, "公司账号占 %s，去向：", usagePercent(companyShare))

	byFeature := map[string]int{}
	featureOrder := make([]string, 0)
	companyTotal := 0
	for _, row := range rows {
		if row.Account != "company" {
			continue
		}
		n := row.TotalTokens
		companyTotal += n
		if _, seen := byFeature[row.Feature]; !seen {
			featureOrder = append(featureOrder, row.Feature)
		}
		byFeature[row.Feature] += n
	}
	if companyTotal == 0 {
		for _, row := range rows {
			if row.Account != "company" {
				continue
			}
			companyTotal += row.Requests
			byFeature[row.Feature] += row.Requests
		}
	}
	sort.Slice(featureOrder, func(i, j int) bool {
		if byFeature[featureOrder[i]] != byFeature[featureOrder[j]] {
			return byFeature[featureOrder[i]] > byFeature[featureOrder[j]]
		}
		return featureOrder[i] < featureOrder[j]
	})
	parts := make([]string, 0, len(featureOrder))
	for _, feature := range featureOrder {
		parts = append(parts, fmt.Sprintf("%s %s", usageFeatureLabel(feature), usagePercent(usageShare(byFeature[feature], companyTotal))))
	}
	b.WriteString(strings.Join(parts, "、"))
	b.WriteString("。")
	b.WriteString(note())
	return b.String()
}

// parseUsageMonth validates a YYYY-MM month and returns its [start, end) local
// bounds. An empty month means the current local month.
func parseUsageMonth(month string, now time.Time) (string, time.Time, time.Time, error) {
	month = strings.TrimSpace(month)
	if month == "" {
		local := now.In(time.Local)
		month = local.Format("2006-01")
	}
	start, err := time.ParseInLocation("2006-01", month, time.Local)
	if err != nil || start.Format("2006-01") != month {
		return "", time.Time{}, time.Time{}, fmt.Errorf("month 必须是 YYYY-MM 格式，收到 %q", month)
	}
	return month, start, start.AddDate(0, 1, 0), nil
}

// loadUsageReport reads the month's usage and builds the report.
func (s *Server) loadUsageReport(ctx context.Context, month string, now time.Time) (usageReport, error) {
	month, start, end, err := parseUsageMonth(month, now)
	if err != nil {
		return usageReport{}, err
	}
	us := s.currentUsageStore()
	rs, ok := us.(UsageRollupStore)
	if !ok || rs == nil {
		return usageReport{}, errUsageStoreUnavailable
	}
	rctx, cancel := context.WithTimeout(ctx, usageReportTimeout)
	defer cancel()
	aggs, err := rs.GatewayUsageMonth(rctx, start, end)
	if err != nil {
		return usageReport{}, err
	}
	report := buildUsageReport(month, aggs, now)
	report.Timezone = localTimezoneName(now)
	return report, nil
}

var errUsageStoreUnavailable = fmt.Errorf("用量存储不可用")

func localTimezoneName(now time.Time) string {
	if name := now.In(time.Local).Location().String(); name != "" && name != "Local" {
		return name
	}
	if zone, _ := now.In(time.Local).Zone(); zone != "" {
		return zone
	}
	return "UTC"
}

func (s *Server) handleUsageReport(w http.ResponseWriter, r *http.Request) {
	report, err := s.loadUsageReport(r.Context(), r.URL.Query().Get("month"), time.Now())
	if err != nil {
		status := http.StatusInternalServerError
		if err == errUsageStoreUnavailable {
			status = http.StatusServiceUnavailable
		} else if strings.HasPrefix(err.Error(), "month ") {
			status = http.StatusBadRequest
		}
		writeAPIError(w, status, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, report)
}

// handleUsageExport downloads the month's usage proof as CSV or Markdown.
func (s *Server) handleUsageExport(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "md"
	}
	if format != "csv" && format != "md" {
		writeAPIError(w, http.StatusBadRequest, fmt.Sprintf("format 只支持 csv 或 md，收到 %q", format))
		return
	}
	report, err := s.loadUsageReport(r.Context(), r.URL.Query().Get("month"), time.Now())
	if err != nil {
		status := http.StatusInternalServerError
		if err == errUsageStoreUnavailable {
			status = http.StatusServiceUnavailable
		} else if strings.HasPrefix(err.Error(), "month ") {
			status = http.StatusBadRequest
		}
		writeAPIError(w, status, err.Error())
		return
	}
	name := "silphium-usage-" + report.Month + "." + format
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		_, _ = w.Write(renderUsageCSV(report))
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(renderUsageMarkdown(report)))
}

// renderUsageCSV renders the report as UTF-8 CSV (with BOM so spreadsheet
// apps read the Chinese headers correctly).
func renderUsageCSV(report usageReport) []byte {
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{
		"月份", "账号", "账号标签", "来源", "功能", "厂商", "模型", "供应商",
		"请求数", "prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "cache_write_tokens",
	})
	for _, row := range report.Rows {
		_ = cw.Write([]string{
			report.Month, row.Account, usageAccountLabel(row.Account),
			row.Caller, usageFeatureLabel(row.Feature), row.Provider, row.Model, row.Vendor,
			strconv.Itoa(row.Requests), strconv.Itoa(row.PromptTokens), strconv.Itoa(row.CompletionTokens),
			strconv.Itoa(row.TotalTokens), strconv.Itoa(row.CachedTokens), strconv.Itoa(row.CacheWriteTokens),
		})
	}
	cw.Flush()
	return buf.Bytes()
}

// renderUsageMarkdown renders the human-readable monthly usage proof.
func renderUsageMarkdown(report usageReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Silphium 月度用量报表 — %s\n\n", report.Month)
	fmt.Fprintf(&b, "- 生成时间：%s（%s）\n", report.GeneratedAt.In(time.Local).Format("2006-01-02 15:04"), report.Timezone)
	fmt.Fprintf(&b, "- 统计范围：%s 自然月（月内每个自然日按网关本机时区的 00:00 切分）\n", report.Month)
	b.WriteString("- 口径：每条网关用量的请求数、prompt / completion / total tokens 与缓存命中 tokens；账号归属取请求发生时所用厂商的标注\n\n")

	b.WriteString("## 账号汇总\n\n")
	b.WriteString("| 账号 | 请求数 | Prompt tokens | Completion tokens | Total tokens | 占比 |\n")
	b.WriteString("|------|-------:|--------------:|------------------:|-------------:|-----:|\n")
	for _, acc := range report.Accounts {
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s |\n",
			acc.Label, acc.Requests, acc.PromptTokens, acc.CompletionTokens, acc.TotalTokens, usagePercent(acc.Share))
	}
	fmt.Fprintf(&b, "| 合计 | %d | %d | %d | %d | 100.0%% |\n\n",
		report.Totals.Requests, report.Totals.PromptTokens, report.Totals.CompletionTokens, report.Totals.TotalTokens)

	b.WriteString("## 结论\n\n")
	b.WriteString(report.Conclusion + "\n\n")

	b.WriteString("## 明细（账号 × 来源 × 功能 × 厂商 × 模型）\n\n")
	if len(report.Rows) == 0 {
		b.WriteString("本月暂无用量记录。\n\n")
	} else {
		b.WriteString("| 账号 | 来源 | 功能 | 厂商 | 模型 | 请求数 | Prompt | Completion | Total | 缓存命中 |\n")
		b.WriteString("|------|------|------|------|------|-------:|-------:|-----------:|------:|---------:|\n")
		for _, row := range report.Rows {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %d | %d | %d | %d | %d |\n",
				usageAccountLabel(row.Account), usageCallerLabel(row.Caller), usageFeatureLabel(row.Feature),
				row.Provider, row.Model, row.Requests, row.PromptTokens, row.CompletionTokens, row.TotalTokens, row.CachedTokens)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 脚注\n\n")
	b.WriteString("- 不含网关内置网页对话与记忆抽取等直连模型调用（不走代理、暂不入账）。\n")
	b.WriteString("- 0.17.0 之前写入的记录没有来源字段，归入「未标注」。\n")
	b.WriteString("- 本报表按 tokens 统计用量归属，不折算金额；计费以百炼账单为准。\n")
	return b.String()
}
