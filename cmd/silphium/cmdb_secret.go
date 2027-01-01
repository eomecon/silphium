package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/eomecon/silphium/internal/cmdb"
)

// cmdbSecretStdinLimit caps what --from-stdin accepts; the server enforces
// cmdb.MaxSecretValueBytes too.
const cmdbSecretStdinLimit = cmdb.MaxSecretValueBytes + 1

func runCMDBSecret(args []string) error {
	if len(args) == 0 {
		cmdbSecretUsage()
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		cmdbSecretUsage()
		return nil
	case "set":
		return runCMDBSecretSet(args[1:])
	case "ls", "list":
		return runCMDBSecretList(args[1:])
	case "rm", "delete":
		return runCMDBSecretDelete(args[1:])
	default:
		return fmt.Errorf("未知 cmdb secret 子命令: %s", args[0])
	}
}

func cmdbSecretUsage() {
	_, _ = fmt.Fprint(os.Stderr, `silphium cmdb secret 用法:

  set <ci-key> <name> [--kind password|token|ssh_key|kubeconfig] [--from-stdin]
        写入或轮换一条密钥。默认在交互式终端里明文显示输入两次（两次需一致，便于核对）；
        --from-stdin 从管道读取（如密码管理器）。值按单行读取，多行内容（如 kubeconfig）请用
        --from-stdin。不接受把密钥写在参数里，回执只打印指纹与版本。
  ls  <ci-key> [--json]
        列出某个 CI 的密钥元数据（名称 / 类型 / 指纹 / 版本 / 更新时间），不返回值。
  rm  <ci-key> <name>
        删除一条密钥（写 secret_deleted 事件）。

说明:
  - 密钥值加密后写入 cmdb_secret，主密钥来自 ~/.silphium/access/master.key（或 SILPHIUM_ACCESS_MASTER_KEY）。
  - 所有读取接口只返回元数据；真正使用请通过 access / ops 的 cmdb://<ci-key>/<name> 引用。
`)
}

func runCMDBSecretSet(args []string) error {
	fs := newFlagSet("cmdb secret set")
	kind := fs.String("kind", cmdb.SecretKindPassword, "密钥类型: password|token|ssh_key|kubeconfig")
	fromStdin := fs.Bool("from-stdin", false, "从标准输入读取密钥值（管道）；否则在交互式终端里明文输入两次")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("用法: silphium cmdb secret set <ci-key> <name> [--kind password|token|ssh_key|kubeconfig] [--from-stdin]")
	}
	ciKey, name := pos[0], pos[1]
	var value string
	if *fromStdin {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, cmdbSecretStdinLimit))
		if err != nil {
			return fmt.Errorf("读取标准输入失败: %w", err)
		}
		if len(raw) >= cmdbSecretStdinLimit {
			return fmt.Errorf("标准输入超过 %d 字节上限", cmdb.MaxSecretValueBytes)
		}
		value = strings.TrimRight(string(raw), "\r\n")
		if value == "" {
			return fmt.Errorf("标准输入为空，未写入")
		}
	} else {
		if !term.IsTerminal(os.Stdin.Fd()) {
			return fmt.Errorf("写入密钥需要在交互式终端里明文输入，或用 --from-stdin 从管道读取；不接受把密钥写在命令行参数里")
		}
		value, err = readCMDBSecretInteractive(os.Stdin, os.Stderr)
		if err != nil {
			return err
		}
	}
	body := map[string]string{"name": name, "kind": *kind, "value": value}
	data, err := cmdbDo(context.Background(), http.MethodPost, "/api/cmdb/cis/"+cmdbEscapeKey(ciKey)+"/secrets", nil, body)
	if err != nil {
		return err
	}
	var resp struct {
		Secret  cmdb.SecretMeta `json:"secret"`
		Warning string          `json:"warning"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	verb := "已写入"
	if resp.Secret.Rev > 1 {
		verb = "已轮换"
	}
	fmt.Printf("%s %s/%s kind=%s rev=%d 指纹=%s\n", verb, ciKey, name, resp.Secret.Kind, resp.Secret.Rev, resp.Secret.Fingerprint)
	cmdbWarning(resp.Warning)
	return nil
}

// readCMDBSecretInteractive reads a secret value twice from a terminal with
// plaintext echo, so the operator sees exactly what was typed and can check it
// before anything is sent to the gateway. The terminal does the echoing; this
// helper only prints the prompts and never echoes or masks the value itself.
// Only the line terminator is stripped (one line per entry); empty values,
// values over the size limit and two different entries are rejected here.
func readCMDBSecretInteractive(in io.Reader, out io.Writer) (string, error) {
	sc := bufio.NewScanner(in)
	// Leave room for the line terminator; the value length is checked below.
	sc.Buffer(make([]byte, 0, 4096), cmdb.MaxSecretValueBytes+2)
	read := func(prompt string) (string, error) {
		if _, err := fmt.Fprint(out, prompt); err != nil {
			return "", fmt.Errorf("写出提示失败: %w", err)
		}
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				if errors.Is(err, bufio.ErrTooLong) {
					return "", fmt.Errorf("密钥值超过 %d 字节上限，未写入", cmdb.MaxSecretValueBytes)
				}
				return "", fmt.Errorf("读取输入失败: %w", err)
			}
			return "", fmt.Errorf("未读到输入，未写入")
		}
		v := sc.Text()
		if len(v) > cmdb.MaxSecretValueBytes {
			return "", fmt.Errorf("密钥值超过 %d 字节上限，未写入", cmdb.MaxSecretValueBytes)
		}
		return v, nil
	}
	first, err := read("请输入密钥值（明文显示，单行，输入后回车）: ")
	if err != nil {
		return "", err
	}
	second, err := read("请再输入一次确认: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", fmt.Errorf("两次输入不一致，未写入")
	}
	if first == "" {
		return "", fmt.Errorf("密钥值为空，未写入")
	}
	return first, nil
}

func runCMDBSecretList(args []string) error {
	fs := newFlagSet("cmdb secret ls")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium cmdb secret ls <ci-key> [--json]")
	}
	ciKey := pos[0]
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/cis/"+cmdbEscapeKey(ciKey)+"/secrets", nil, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp struct {
		Items   []cmdb.SecretMeta `json:"items"`
		Warning string            `json:"warning"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	if len(resp.Items) == 0 {
		fmt.Printf("%s: 没有密钥\n", ciKey)
		cmdbWarning(resp.Warning)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tKIND\tFINGERPRINT\tREV\tUPDATED_BY\tUPDATED_AT")
	for _, it := range resp.Items {
		updated := ""
		if !it.UpdatedAt.IsZero() {
			updated = it.UpdatedAt.Local().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", it.Name, it.Kind, it.Fingerprint, it.Rev, it.UpdatedBy, updated)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	cmdbWarning(resp.Warning)
	return nil
}

func runCMDBSecretDelete(args []string) error {
	fs := newFlagSet("cmdb secret rm")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("用法: silphium cmdb secret rm <ci-key> <name>")
	}
	ciKey, name := pos[0], pos[1]
	path := "/api/cmdb/cis/" + cmdbEscapeKey(ciKey) + "/secrets/" + cmdbEscapeKey(name)
	data, err := cmdbDo(context.Background(), http.MethodDelete, path, nil, nil)
	if err != nil {
		return err
	}
	var resp struct {
		Deleted bool   `json:"deleted"`
		Warning string `json:"warning"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	if !resp.Deleted {
		return errors.New("网关未确认删除")
	}
	fmt.Printf("已删除 %s/%s\n", ciKey, name)
	cmdbWarning(resp.Warning)
	return nil
}
