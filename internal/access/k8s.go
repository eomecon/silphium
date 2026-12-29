package access

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"gopkg.in/yaml.v3"
)

const (
	kubeMaxBodyBytes     = 1 << 20
	kubeMaxResponseBytes = 2 << 20
	kubeMaxExecOutput    = 1 << 20
	kubeExecProtocol     = "v4.channel.k8s.io"
)

const (
	KubeVerbGet         = "get"
	KubeVerbList        = "list"
	KubeVerbCreate      = "create"
	KubeVerbUpdate      = "update"
	KubeVerbPatch       = "patch"
	KubeVerbDelete      = "delete"
	KubeVerbLogs        = "logs"
	KubeVerbExec        = "exec"
	KubeVerbPortForward = "port-forward"
)

var (
	kubeNamePattern     = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	kubeLabelPattern    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	kubeGroupPattern    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	kubeResourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)
)

var kubeResourceAliases = map[string]string{
	"pod":                "pods",
	"po":                 "pods",
	"deployment":         "deployments",
	"deploy":             "deployments",
	"service":            "services",
	"svc":                "services",
	"configmap":          "configmaps",
	"cm":                 "configmaps",
	"secret":             "secrets",
	"namespace":          "namespaces",
	"ns":                 "namespaces",
	"node":               "nodes",
	"no":                 "nodes",
	"job":                "jobs",
	"cronjob":            "cronjobs",
	"statefulset":        "statefulsets",
	"daemonset":          "daemonsets",
	"replicaset":         "replicasets",
	"pvc":                "persistentvolumeclaims",
	"pv":                 "persistentvolumes",
	"serviceaccount":     "serviceaccounts",
	"sa":                 "serviceaccounts",
	"role":               "roles",
	"rolebinding":        "rolebindings",
	"clusterrole":        "clusterroles",
	"clusterrolebinding": "clusterrolebindings",
	"ingress":            "ingresses",
	"event":              "events",
	"endpoint":           "endpoints",
	"storageclass":       "storageclasses",
	"crd":                "customresourcedefinitions",
}

var kubeClusterScoped = map[string]bool{
	"namespaces":                      true,
	"nodes":                           true,
	"persistentvolumes":               true,
	"clusterroles":                    true,
	"clusterrolebindings":             true,
	"storageclasses":                  true,
	"customresourcedefinitions":       true,
	"priorityclasses":                 true,
	"runtimeclasses":                  true,
	"csidrivers":                      true,
	"csinodes":                        true,
	"volumeattachments":               true,
	"mutatingwebhookconfigurations":   true,
	"validatingwebhookconfigurations": true,
	"apiservices":                     true,
	"certificatesigningrequests":      true,
	"podsecuritypolicies":             true,
}

type KubeOperation struct {
	Verb          string
	Resource      string
	APIGroup      string
	APIVersion    string
	Namespace     string
	Name          string
	Container     string
	Command       []string
	Port          int
	Path          string
	PatchType     string
	Body          string
	ClusterScoped bool
}

func (op KubeOperation) policyNamespace() string {
	if op.ClusterScoped {
		return "_cluster"
	}
	return op.Namespace
}

func (op KubeOperation) canonical() string {
	return op.Verb + " " + op.Resource + " " + op.policyNamespace()
}

func normalizeKubeOperation(req *K8sRequest, _ Target) (KubeOperation, error) {
	if req == nil {
		return KubeOperation{}, fmt.Errorf("%w: 缺少 k8s 操作", ErrValidation)
	}
	op := KubeOperation{
		Verb:       strings.ToLower(strings.TrimSpace(req.Verb)),
		Resource:   strings.ToLower(strings.TrimSpace(req.Resource)),
		APIGroup:   strings.ToLower(strings.TrimSpace(req.APIGroup)),
		APIVersion: strings.ToLower(strings.TrimSpace(req.APIVersion)),
		Namespace:  strings.ToLower(strings.TrimSpace(req.Namespace)),
		Name:       strings.ToLower(strings.TrimSpace(req.Name)),
		Container:  strings.ToLower(strings.TrimSpace(req.Container)),
		Path:       strings.TrimSpace(req.Path),
		PatchType:  strings.ToLower(strings.TrimSpace(req.PatchType)),
		Body:       req.Body,
	}
	if op.APIGroup == "core" || op.APIGroup == "v1" {
		op.APIGroup = ""
	}
	if op.APIVersion == "" {
		op.APIVersion = "v1"
	}
	if alias, ok := kubeResourceAliases[op.Resource]; ok {
		op.Resource = alias
	}
	switch op.Verb {
	case KubeVerbGet, KubeVerbList, KubeVerbCreate, KubeVerbUpdate,
		KubeVerbPatch, KubeVerbDelete, KubeVerbLogs, KubeVerbExec, KubeVerbPortForward:
	default:
		return KubeOperation{}, fmt.Errorf("%w: 不支持的 k8s verb", ErrValidation)
	}
	if !kubeResourcePattern.MatchString(op.Resource) || len(op.Resource) > 253 {
		return KubeOperation{}, fmt.Errorf("%w: k8s resource 无效", ErrValidation)
	}
	if op.APIGroup != "" && (!kubeGroupPattern.MatchString(op.APIGroup) || len(op.APIGroup) > 253) {
		return KubeOperation{}, fmt.Errorf("%w: k8s api_group 无效", ErrValidation)
	}
	if !kubeGroupPattern.MatchString(op.APIVersion) || len(op.APIVersion) > 63 {
		return KubeOperation{}, fmt.Errorf("%w: k8s api_version 无效", ErrValidation)
	}
	op.ClusterScoped = kubeClusterScoped[op.Resource]
	if op.ClusterScoped {
		if op.Namespace != "" && op.Namespace != "_cluster" {
			return KubeOperation{}, fmt.Errorf("%w: cluster-scoped resource 不接受 namespace", ErrValidation)
		}
		op.Namespace = ""
	} else {
		if op.Namespace == "" {
			op.Namespace = "default"
		}
		if !kubeLabelPattern.MatchString(op.Namespace) || len(op.Namespace) > 63 {
			return KubeOperation{}, fmt.Errorf("%w: k8s namespace 无效", ErrValidation)
		}
	}
	if op.Name != "" && (!kubeNamePattern.MatchString(op.Name) || len(op.Name) > 253) {
		return KubeOperation{}, fmt.Errorf("%w: k8s name 无效", ErrValidation)
	}
	if op.Container != "" && (!kubeLabelPattern.MatchString(op.Container) || len(op.Container) > 63) {
		return KubeOperation{}, fmt.Errorf("%w: k8s container 无效", ErrValidation)
	}
	for _, cmd := range req.Command {
		if strings.ContainsRune(cmd, 0) {
			return KubeOperation{}, fmt.Errorf("%w: k8s command 包含 NUL", ErrValidation)
		}
		op.Command = append(op.Command, cmd)
	}
	if len(op.Command) > 256 {
		return KubeOperation{}, fmt.Errorf("%w: k8s command 参数过多", ErrValidation)
	}
	totalCommand := 0
	for _, cmd := range op.Command {
		totalCommand += len(cmd)
	}
	if totalCommand > 64<<10 {
		return KubeOperation{}, fmt.Errorf("%w: k8s command 超过上限", ErrValidation)
	}
	op.Port = req.Port
	if len(op.Body) > kubeMaxBodyBytes {
		return KubeOperation{}, fmt.Errorf("%w: k8s body 超过上限", ErrValidation)
	}
	switch op.Verb {
	case KubeVerbGet, KubeVerbUpdate, KubeVerbPatch, KubeVerbDelete:
		if op.Name == "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s %s 需要 name", ErrValidation, op.Verb)
		}
	case KubeVerbList:
		if op.Name != "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s list 不接受 name", ErrValidation)
		}
	}
	switch op.Verb {
	case KubeVerbCreate, KubeVerbUpdate, KubeVerbPatch:
		if strings.TrimSpace(op.Body) == "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s %s 需要 JSON body", ErrValidation, op.Verb)
		}
		if !json.Valid([]byte(op.Body)) {
			return KubeOperation{}, fmt.Errorf("%w: k8s body 不是有效 JSON", ErrValidation)
		}
	default:
		if op.Body != "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s %s 不接受 body", ErrValidation, op.Verb)
		}
	}
	switch op.Verb {
	case KubeVerbPatch:
		switch op.PatchType {
		case "", "merge":
			op.PatchType = "application/merge-patch+json"
		case "strategic":
			op.PatchType = "application/strategic-merge-patch+json"
		case "json":
			op.PatchType = "application/json-patch+json"
		default:
			return KubeOperation{}, fmt.Errorf("%w: k8s patch_type 仅支持 merge/strategic/json", ErrValidation)
		}
	case KubeVerbExec:
		if op.Resource != "pods" {
			return KubeOperation{}, fmt.Errorf("%w: k8s exec 仅支持 pods", ErrValidation)
		}
		if op.Name == "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s exec 需要 name", ErrValidation)
		}
		if len(op.Command) == 0 {
			return KubeOperation{}, fmt.Errorf("%w: k8s exec 需要 command", ErrValidation)
		}
		if op.Port != 0 || op.Path != "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s exec 不接受 port/path", ErrValidation)
		}
	case KubeVerbLogs:
		if op.Resource != "pods" {
			return KubeOperation{}, fmt.Errorf("%w: k8s logs 仅支持 pods", ErrValidation)
		}
		if op.Name == "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s logs 需要 name", ErrValidation)
		}
		if len(op.Command) > 0 || op.Port != 0 || op.Path != "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s logs 不接受 command/port/path", ErrValidation)
		}
	case KubeVerbPortForward:
		if op.Resource != "pods" {
			return KubeOperation{}, fmt.Errorf("%w: k8s port-forward 仅支持 pods", ErrValidation)
		}
		if op.Name == "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s port-forward 需要 name", ErrValidation)
		}
		if op.Port <= 0 || op.Port > 65535 {
			return KubeOperation{}, fmt.Errorf("%w: k8s port-forward 端口无效", ErrValidation)
		}
		if len(op.Command) > 0 || op.Container != "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s port-forward 不接受 command/container", ErrValidation)
		}
		if op.Path == "" {
			op.Path = "/"
		}
		if !strings.HasPrefix(op.Path, "/") || strings.Contains(op.Path, "..") ||
			strings.ContainsAny(op.Path, "\r\n\x00") {
			return KubeOperation{}, fmt.Errorf("%w: k8s port-forward path 无效", ErrValidation)
		}
	case KubeVerbGet:
		if len(op.Command) > 0 || op.Port != 0 || op.Path != "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s %s 不接受 command/port/path", ErrValidation, op.Verb)
		}
	default:
		if len(op.Command) > 0 || op.Port != 0 || op.Path != "" {
			return KubeOperation{}, fmt.Errorf("%w: k8s %s 不接受 command/port/path", ErrValidation, op.Verb)
		}
	}
	if op.PatchType != "" && op.Verb != KubeVerbPatch {
		return KubeOperation{}, fmt.Errorf("%w: 仅 patch 支持 patch_type", ErrValidation)
	}
	return op, nil
}

func kubeVerbEffect(verb string) string {
	switch verb {
	case KubeVerbGet, KubeVerbList, KubeVerbLogs, KubeVerbPortForward:
		return EffectRead
	case KubeVerbCreate, KubeVerbUpdate, KubeVerbPatch:
		return EffectWrite
	default:
		return EffectDestructive
	}
}

func kubeEntryAllowed(list []string, value string) bool {
	for _, entry := range list {
		if entry == "*" || entry == value {
			return true
		}
	}
	return false
}

func kubeDenied(patterns []string, op KubeOperation) (string, bool) {
	canonical := op.canonical()
	for _, pattern := range patterns {
		re, err := compileSQLPolicyPattern(pattern)
		if err != nil {
			return fmt.Sprintf("kube_deny 正则无效: %v", err), true
		}
		if re.MatchString(canonical) {
			return "Kubernetes 操作命中 kube_deny", true
		}
	}
	return "", false
}

func checkKubePolicy(effect string, op KubeOperation, base []Grant) Decision {
	var best *Grant
	bestRank := 0
	sawLowerEffect := false
	sawNotAllowed := false
	for i := range base {
		g := &base[i]
		if len(g.KubeNamespaces) == 0 || len(g.KubeResources) == 0 || len(g.KubeVerbs) == 0 {
			continue
		}
		if reason, denied := kubeDenied(g.KubeDeny, op); denied {
			return Decision{Effect: effect, Reason: reason, GrantKey: g.Key}
		}
		if !kubeEntryAllowed(g.KubeVerbs, op.Verb) ||
			!kubeEntryAllowed(g.KubeResources, op.Resource) ||
			!kubeEntryAllowed(g.KubeNamespaces, op.policyNamespace()) {
			sawNotAllowed = true
			continue
		}
		rank := effectRank(g.Effect)
		if rank < effectRank(effect) {
			sawLowerEffect = true
			continue
		}
		if best == nil || rank < bestRank || (rank == bestRank && g.Key < best.Key) {
			best = g
			bestRank = rank
		}
	}
	if best == nil {
		if sawLowerEffect {
			return Decision{Effect: effect, Reason: "授权 effect 不足"}
		}
		if sawNotAllowed {
			return Decision{Effect: effect, Reason: "Kubernetes 操作不在 kube_verbs/kube_resources/kube_namespaces 范围内"}
		}
		return Decision{Effect: effect, Reason: "没有匹配的授权"}
	}
	decision := Decision{
		Allow:            true,
		Effect:           effect,
		RequiresApproval: effect == EffectDestructive || best.RequireApproval,
		GrantKey:         best.Key,
		MatchedRule:      "grant:" + best.Key + ":" + op.Verb + "/" + op.Resource + "/" + op.policyNamespace(),
		Constraints:      grantConstraints(best),
	}
	if decision.RequiresApproval {
		decision.Reason = "requires approval"
	}
	return decision
}

// kubeconfig parsing -------------------------------------------------------

type kubeConfigFile struct {
	CurrentContext string             `yaml:"current-context"`
	Clusters       []kubeNamedCluster `yaml:"clusters"`
	Contexts       []kubeNamedContext `yaml:"contexts"`
	Users          []kubeNamedUser    `yaml:"users"`
}

type kubeNamedCluster struct {
	Name    string      `yaml:"name"`
	Cluster kubeCluster `yaml:"cluster"`
}

type kubeCluster struct {
	Server                   string `yaml:"server"`
	CertificateAuthority     string `yaml:"certificate-authority"`
	CertificateAuthorityData string `yaml:"certificate-authority-data"`
	InsecureSkipTLSVerify    bool   `yaml:"insecure-skip-tls-verify"`
	TLSServerName            string `yaml:"tls-server-name"`
}

type kubeNamedContext struct {
	Name    string      `yaml:"name"`
	Context kubeContext `yaml:"context"`
}

type kubeContext struct {
	Cluster   string `yaml:"cluster"`
	User      string `yaml:"user"`
	Namespace string `yaml:"namespace"`
}

type kubeNamedUser struct {
	Name string   `yaml:"name"`
	User kubeUser `yaml:"user"`
}

type kubeUser struct {
	Token                 string         `yaml:"token"`
	TokenFile             string         `yaml:"tokenFile"`
	Username              string         `yaml:"username"`
	Password              string         `yaml:"password"`
	ClientCertificate     string         `yaml:"client-certificate"`
	ClientCertificateData string         `yaml:"client-certificate-data"`
	ClientKey             string         `yaml:"client-key"`
	ClientKeyData         string         `yaml:"client-key-data"`
	Exec                  map[string]any `yaml:"exec"`
	AuthProvider          map[string]any `yaml:"auth-provider"`
}

type KubeConnection struct {
	Server    string
	Context   string
	Token     string
	Username  string
	Password  string
	TLSConfig *tls.Config
	redaction []string
	host      string
}

func (c *KubeConnection) RedactionValues() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.redaction...)
}

func parseKubeConnection(target Target, material SecretMaterial) (*KubeConnection, error) {
	if len(material.Kubeconfig) == 0 {
		return nil, fmt.Errorf("%w: kubeconfig 为空", ErrSecretUnavailable)
	}
	var cfg kubeConfigFile
	if err := yaml.Unmarshal(material.Kubeconfig, &cfg); err != nil {
		return nil, fmt.Errorf("%w: kubeconfig 解析失败", ErrSecretUnavailable)
	}
	contextName := strings.TrimSpace(target.KubeContext)
	if contextName == "" {
		contextName = strings.TrimSpace(cfg.CurrentContext)
	}
	if contextName == "" {
		return nil, fmt.Errorf("%w: kubeconfig 缺少 context", ErrSecretUnavailable)
	}
	var ctx *kubeContext
	for i := range cfg.Contexts {
		if cfg.Contexts[i].Name == contextName {
			ctx = &cfg.Contexts[i].Context
			break
		}
	}
	if ctx == nil {
		return nil, fmt.Errorf("%w: kubeconfig 未找到 context", ErrSecretUnavailable)
	}
	var cluster *kubeCluster
	for i := range cfg.Clusters {
		if cfg.Clusters[i].Name == ctx.Cluster {
			cluster = &cfg.Clusters[i].Cluster
			break
		}
	}
	if cluster == nil || strings.TrimSpace(cluster.Server) == "" {
		return nil, fmt.Errorf("%w: kubeconfig 缺少 cluster server", ErrSecretUnavailable)
	}
	var user kubeUser
	foundUser := false
	for i := range cfg.Users {
		if cfg.Users[i].Name == ctx.User {
			user = cfg.Users[i].User
			foundUser = true
			break
		}
	}
	if !foundUser {
		return nil, fmt.Errorf("%w: kubeconfig 未找到 user", ErrSecretUnavailable)
	}
	if len(user.Exec) > 0 || len(user.AuthProvider) > 0 {
		return nil, fmt.Errorf("%w: kubeconfig exec/auth-provider 认证不受支持", ErrSecretUnavailable)
	}
	if user.TokenFile != "" || user.ClientCertificate != "" || user.ClientKey != "" {
		return nil, fmt.Errorf("%w: kubeconfig 文件路径引用不受支持，请内联 data 字段", ErrSecretUnavailable)
	}
	if cluster.CertificateAuthority != "" {
		return nil, fmt.Errorf("%w: kubeconfig certificate-authority 文件引用不受支持，请内联 data 字段", ErrSecretUnavailable)
	}
	rawServer := strings.TrimSpace(cluster.Server)
	serverURL, err := url.Parse(rawServer)
	if err != nil || (serverURL.Scheme != "https" && serverURL.Scheme != "http") || serverURL.Host == "" {
		return nil, fmt.Errorf("%w: kubeconfig server 无效", ErrSecretUnavailable)
	}
	if serverURL.User != nil {
		return nil, fmt.Errorf("%w: kubeconfig server 不允许包含用户信息", ErrSecretUnavailable)
	}
	if strings.TrimSpace(target.Address) != "" {
		host := strings.TrimSpace(target.Address)
		if target.Port > 0 {
			host = net.JoinHostPort(host, fmt.Sprintf("%d", target.Port))
		} else if serverURL.Port() != "" {
			host = net.JoinHostPort(host, serverURL.Port())
		}
		serverURL.Host = host
	}
	if serverURL.Scheme == "http" && !isLoopbackKubeHost(serverURL.Hostname()) {
		return nil, fmt.Errorf("%w: kubeconfig 明文 HTTP 仅允许回环地址", ErrSecretUnavailable)
	}
	conn := &KubeConnection{
		Server:   strings.TrimRight(serverURL.String(), "/"),
		Context:  contextName,
		Token:    strings.TrimSpace(user.Token),
		Username: strings.TrimSpace(user.Username),
		Password: user.Password,
		host:     serverURL.Host,
	}
	if conn.Token != "" {
		conn.redaction = append(conn.redaction, conn.Token)
	}
	if conn.Password != "" {
		conn.redaction = append(conn.redaction, conn.Password)
	}
	if user.ClientKeyData != "" {
		if key, kerr := base64.StdEncoding.DecodeString(user.ClientKeyData); kerr == nil {
			conn.redaction = append(conn.redaction, string(key))
		}
	}
	hasClientCert := user.ClientCertificateData != "" || user.ClientKeyData != ""
	if hasClientCert && (user.ClientCertificateData == "" || user.ClientKeyData == "") {
		return nil, fmt.Errorf("%w: kubeconfig client 证书需要同时提供 cert 和 key data", ErrSecretUnavailable)
	}
	if conn.Token == "" && (conn.Username == "" || conn.Password == "") && !hasClientCert {
		return nil, fmt.Errorf("%w: kubeconfig 缺少认证材料", ErrSecretUnavailable)
	}
	if serverURL.Scheme == "https" {
		tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: serverURL.Hostname()}
		if strings.TrimSpace(cluster.TLSServerName) != "" {
			tlsConfig.ServerName = strings.TrimSpace(cluster.TLSServerName)
		}
		if cluster.InsecureSkipTLSVerify {
			tlsConfig.InsecureSkipVerify = true
		} else if cluster.CertificateAuthorityData != "" {
			caPEM, decodeErr := base64.StdEncoding.DecodeString(cluster.CertificateAuthorityData)
			if decodeErr != nil {
				return nil, fmt.Errorf("%w: kubeconfig CA data 无效", ErrSecretUnavailable)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(caPEM) {
				return nil, fmt.Errorf("%w: kubeconfig CA data 无法解析", ErrSecretUnavailable)
			}
			tlsConfig.RootCAs = pool
		}
		if hasClientCert {
			certPEM, certErr := base64.StdEncoding.DecodeString(user.ClientCertificateData)
			if certErr != nil {
				return nil, fmt.Errorf("%w: kubeconfig client 证书 data 无效", ErrSecretUnavailable)
			}
			keyPEM, keyErr := base64.StdEncoding.DecodeString(user.ClientKeyData)
			if keyErr != nil {
				return nil, fmt.Errorf("%w: kubeconfig client 密钥 data 无效", ErrSecretUnavailable)
			}
			pair, pairErr := tls.X509KeyPair(certPEM, keyPEM)
			if pairErr != nil {
				return nil, fmt.Errorf("%w: kubeconfig client 证书密钥无效", ErrSecretUnavailable)
			}
			tlsConfig.Certificates = []tls.Certificate{pair}
		}
		conn.TLSConfig = tlsConfig
	}
	return conn, nil
}

// HTTP transport -----------------------------------------------------------

type cleanupConn struct {
	net.Conn
	cleanup func()
}

func (c *cleanupConn) Close() error {
	err := c.Conn.Close()
	if c.cleanup != nil {
		c.cleanup()
	}
	return err
}

type KubeHTTPClient struct {
	conn       *KubeConnection
	httpClient *http.Client
	transport  *http.Transport
	dial       func(ctx context.Context, network, addr string) (net.Conn, error)
}

func newKubeHTTPClient(conn *KubeConnection, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*KubeHTTPClient, error) {
	if conn == nil {
		return nil, fmt.Errorf("%w: kubeconfig 未初始化", ErrSecretUnavailable)
	}
	if dial == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		dial = dialer.DialContext
	}
	transport := &http.Transport{
		Proxy:               nil,
		TLSClientConfig:     conn.TLSConfig,
		DialContext:         dial,
		ForceAttemptHTTP2:   false,
		TLSNextProto:        map[string]func(authority string, c *tls.Conn) http.RoundTripper{},
		MaxIdleConns:        4,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	client := &KubeHTTPClient{
		conn:       conn,
		httpClient: &http.Client{Transport: transport},
		transport:  transport,
		dial:       dial,
	}
	return client, nil
}

func (c *KubeHTTPClient) Close() {
	if c != nil && c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

func (c *KubeHTTPClient) newRequest(ctx context.Context, method, path string, body []byte, contentType string, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.conn.Server+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.conn.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.conn.Token)
	} else if c.conn.Username != "" {
		req.SetBasicAuth(c.conn.Username, c.conn.Password)
	}
	return req, nil
}

func (c *KubeHTTPClient) Probe(ctx context.Context) error {
	req, err := c.newRequest(ctx, http.MethodGet, "/version", nil, "", "application/json")
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("k8s API /version 返回状态 %d", resp.StatusCode)
	}
	return nil
}

func kubeResourcePath(op KubeOperation, suffix string) string {
	var b strings.Builder
	if op.APIGroup == "" {
		b.WriteString("/api/")
		b.WriteString(op.APIVersion)
	} else {
		b.WriteString("/apis/")
		b.WriteString(op.APIGroup)
		b.WriteString("/")
		b.WriteString(op.APIVersion)
	}
	if !op.ClusterScoped && op.Namespace != "" {
		b.WriteString("/namespaces/")
		b.WriteString(op.Namespace)
	}
	b.WriteString("/")
	b.WriteString(op.Resource)
	if op.Name != "" {
		b.WriteString("/")
		b.WriteString(op.Name)
	}
	if suffix != "" {
		b.WriteString(suffix)
	}
	return b.String()
}

func runKubeOperation(ctx context.Context, client *KubeHTTPClient, op KubeOperation, maxBytes int) (K8sResult, error) {
	if client == nil {
		return K8sResult{}, fmt.Errorf("%w: kube 客户端未初始化", ErrConnectFailed)
	}
	if maxBytes <= 0 {
		maxBytes = kubeMaxResponseBytes
	}
	result := K8sResult{
		Verb: op.Verb, Resource: op.Resource, APIGroup: op.APIGroup,
		Namespace: op.Namespace, Name: op.Name,
	}
	if op.ClusterScoped {
		result.Namespace = ""
	}
	if op.Verb == KubeVerbExec {
		stdout, stderr, truncated, err := runKubeExec(ctx, client, op, min(kubeMaxExecOutput, maxBytes))
		result.ContentType = "text/plain"
		result.Truncated = truncated
		result.Body = string(stdout)
		if len(stderr) > 0 {
			if result.Body != "" {
				result.Body += "\n"
			}
			result.Body += string(stderr)
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return result, err
			}
			result.StatusCode = 500
			return result, err
		}
		result.StatusCode = http.StatusOK
		return result, nil
	}
	method := http.MethodGet
	path := ""
	contentType := ""
	accept := "application/json"
	var body []byte
	switch op.Verb {
	case KubeVerbGet:
		path = kubeResourcePath(op, "")
	case KubeVerbList:
		path = kubeResourcePath(op, "")
	case KubeVerbCreate:
		method = http.MethodPost
		path = kubeResourcePath(op, "")
		body = []byte(op.Body)
		contentType = "application/json"
	case KubeVerbUpdate:
		method = http.MethodPut
		path = kubeResourcePath(op, "")
		body = []byte(op.Body)
		contentType = "application/json"
	case KubeVerbPatch:
		method = http.MethodPatch
		path = kubeResourcePath(op, "")
		body = []byte(op.Body)
		contentType = op.PatchType
	case KubeVerbDelete:
		method = http.MethodDelete
		path = kubeResourcePath(op, "")
	case KubeVerbLogs:
		path = kubeResourcePath(op, "/log")
		accept = "text/plain"
		contentType = ""
	case KubeVerbPortForward:
		path = kubeResourcePath(op, "") + fmt.Sprintf(":%d/proxy%s", op.Port, op.Path)
		accept = "*/*"
	default:
		return result, fmt.Errorf("%w: 不支持的 k8s verb", ErrValidation)
	}
	if op.Verb == KubeVerbList && !op.ClusterScoped && op.Namespace == "" {
		return result, fmt.Errorf("%w: k8s namespace 缺失", ErrValidation)
	}
	req, err := client.newRequest(ctx, method, path, body, contentType, accept)
	if err != nil {
		return result, err
	}
	resp, err := client.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return result, err
		}
		return result, fmt.Errorf("k8s API 请求失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	if readErr != nil {
		return result, readErr
	}
	if len(raw) > maxBytes {
		raw = raw[:maxBytes]
		result.Truncated = true
	}
	result.StatusCode = resp.StatusCode
	result.ContentType = resp.Header.Get("Content-Type")
	result.Body = string(raw)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("k8s API 返回状态 %d", resp.StatusCode)
	}
	return result, nil
}

func runKubeExec(ctx context.Context, client *KubeHTTPClient, op KubeOperation, maxOutput int) ([]byte, []byte, bool, error) {
	if maxOutput <= 0 {
		maxOutput = kubeMaxExecOutput
	}
	wsURL := client.conn.Server + kubeResourcePath(op, "/exec")
	parsed, err := url.Parse(wsURL)
	if err != nil {
		return nil, nil, false, err
	}
	if parsed.Scheme == "https" {
		parsed.Scheme = "wss"
	} else {
		parsed.Scheme = "ws"
	}
	query := parsed.Query()
	for _, cmd := range op.Command {
		query.Add("command", cmd)
	}
	if op.Container != "" {
		query.Set("container", op.Container)
	}
	query.Set("stdout", "true")
	query.Set("stderr", "true")
	query.Set("stdin", "false")
	query.Set("tty", "false")
	parsed.RawQuery = query.Encode()
	header := http.Header{}
	if client.conn.Token != "" {
		header.Set("Authorization", "Bearer "+client.conn.Token)
	} else if client.conn.Username != "" {
		req := &http.Request{Header: header}
		req.SetBasicAuth(client.conn.Username, client.conn.Password)
	}
	dialer := &websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		Subprotocols:     []string{kubeExecProtocol},
		NetDialContext:   client.dial,
		TLSClientConfig:  client.conn.TLSConfig,
		Proxy:            nil,
	}
	ws, resp, err := dialer.DialContext(ctx, parsed.String(), header)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, nil, false, err
		}
		return nil, nil, false, fmt.Errorf("k8s exec 握手失败: %w", err)
	}
	defer func() { _ = ws.Close() }()
	ws.SetReadLimit(int64(maxOutput) + 64<<10)
	stop := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stop()
	var stdout, stderr bytes.Buffer
	for {
		msgType, data, readErr := ws.ReadMessage()
		if readErr != nil {
			if ctx.Err() != nil {
				return stdout.Bytes(), stderr.Bytes(), false, ctx.Err()
			}
			if websocket.IsCloseError(readErr, websocket.CloseNormalClosure, websocket.CloseGoingAway) || errors.Is(readErr, io.EOF) {
				break
			}
			return stdout.Bytes(), stderr.Bytes(), false, fmt.Errorf("k8s exec 读取失败: %w", readErr)
		}
		if len(data) == 0 || (msgType != websocket.BinaryMessage && msgType != websocket.TextMessage) {
			continue
		}
		channel := data[0]
		payload := data[1:]
		switch channel {
		case 1:
			if stdout.Len()+len(payload) > maxOutput {
				fmt.Fprintf(&stdout, "\n[truncated]")
				return stdout.Bytes(), stderr.Bytes(), true, nil
			}
			stdout.Write(payload)
		case 2:
			if stderr.Len()+len(payload) > maxOutput {
				fmt.Fprintf(&stderr, "\n[truncated]")
				return stdout.Bytes(), stderr.Bytes(), true, nil
			}
			stderr.Write(payload)
		case 3:
			msg := strings.TrimSpace(string(payload))
			var status struct {
				Status  string `json:"status"`
				Message string `json:"message"`
				Reason  string `json:"reason"`
			}
			if json.Unmarshal(payload, &status) == nil && status.Message != "" {
				msg = status.Message
			}
			if msg == "" {
				msg = "exec 返回错误"
			}
			return stdout.Bytes(), stderr.Bytes(), false, errors.New(msg)
		}
	}
	return stdout.Bytes(), stderr.Bytes(), false, nil
}

func isLoopbackKubeHost(host string) bool {
	host = strings.TrimSpace(host)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func redactK8sResult(res *K8sResult, redactor *Redactor) {
	if res == nil || redactor == nil {
		return
	}
	res.Verb = redactor.Redact(res.Verb)
	res.Resource = redactor.Redact(res.Resource)
	res.APIGroup = redactor.Redact(res.APIGroup)
	res.Namespace = redactor.Redact(res.Namespace)
	res.Name = redactor.Redact(res.Name)
	res.ContentType = redactor.Redact(res.ContentType)
	body := redactor.Redact(res.Body)
	if res.Resource == "secrets" {
		if res.Truncated {
			body = redactedMarker
		} else {
			body = redactKubeSecretJSON(body)
		}
	}
	res.Body = body
}

func redactKubeSecretJSON(body string) string {
	var doc any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		return redactedMarker
	}
	redactKubeSecretFields(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		return redactedMarker
	}
	return string(out)
}

func redactKubeSecretFields(v any) {
	switch node := v.(type) {
	case map[string]any:
		for key, val := range node {
			switch strings.ToLower(key) {
			case "data", "stringdata":
				if m, ok := val.(map[string]any); ok {
					for k := range m {
						m[k] = redactedMarker
					}
					node[key] = m
				} else if val != nil {
					node[key] = redactedMarker
				}
				continue
			case "annotations":
				if ann, ok := val.(map[string]any); ok {
					for k, av := range ann {
						if strings.Contains(strings.ToLower(k), "last-applied-configuration") {
							ann[k] = redactEmbeddedKubeSecret(av)
						}
					}
				}
			}
			redactKubeSecretFields(val)
		}
	case []any:
		for _, item := range node {
			redactKubeSecretFields(item)
		}
	}
}

func redactEmbeddedKubeSecret(v any) any {
	raw, ok := v.(string)
	if !ok {
		return redactedMarker
	}
	var doc any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return redactedMarker
	}
	redactKubeSecretFields(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		return redactedMarker
	}
	return string(out)
}

func k8sResultJSON(res *K8sResult, limit int) []byte {
	raw, err := json.Marshal(res)
	if err != nil {
		return []byte(`{}`)
	}
	if limit > 0 && len(raw) > limit {
		res.Truncated = true
		res.Body = res.Body[:0]
		raw, _ = json.Marshal(res)
		if len(raw) > limit {
			raw = []byte(`{"verb":"` + res.Verb + `","resource":"` + res.Resource + `","truncated":true}`)
		}
	}
	return raw
}

func validKubeVerb(verb string) bool {
	switch verb {
	case KubeVerbGet, KubeVerbList, KubeVerbCreate, KubeVerbUpdate,
		KubeVerbPatch, KubeVerbDelete, KubeVerbLogs, KubeVerbExec, KubeVerbPortForward:
		return true
	default:
		return false
	}
}

func kubeOperationSummary(op KubeOperation, redactor *Redactor) string {
	parts := []string{"k8s", op.Verb, op.Resource}
	if !op.ClusterScoped {
		parts = append(parts, op.policyNamespace())
	}
	if op.Name != "" {
		parts = append(parts, op.Name)
	}
	if op.Container != "" {
		parts = append(parts, "container="+op.Container)
	}
	if op.Port > 0 {
		parts = append(parts, fmt.Sprintf("port=%d", op.Port))
	}
	if op.Verb == KubeVerbPortForward && op.Path != "" {
		parts = append(parts, "path="+op.Path)
	}
	if len(op.Command) > 0 {
		parts = append(parts, "command="+strings.Join(op.Command, " "))
	}
	out := strings.Join(parts, " ")
	if redactor != nil {
		return redactor.Redact(out)
	}
	return out
}

func kubeOperationPayload(op KubeOperation, redactor *Redactor) map[string]any {
	payload := map[string]any{
		"verb": op.Verb, "resource": op.Resource, "api_group": op.APIGroup,
		"namespace": op.policyNamespace(), "name": op.Name,
	}
	if op.Container != "" {
		payload["container"] = op.Container
	}
	if op.Port > 0 {
		payload["port"] = op.Port
	}
	if op.Verb == KubeVerbPortForward {
		payload["path"] = op.Path
	}
	if len(op.Command) > 0 {
		payload["command"] = strings.Join(op.Command, " ")
	}
	if op.Body != "" {
		sum := sha256.Sum256([]byte(op.Body))
		payload["body_sha256"] = hex.EncodeToString(sum[:])
		payload["body_bytes"] = len(op.Body)
	}
	if redactor != nil {
		for key, val := range payload {
			if text, ok := val.(string); ok {
				payload[key] = redactor.Redact(text)
			}
		}
	}
	return payload
}
