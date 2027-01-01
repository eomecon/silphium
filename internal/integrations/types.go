// Package integrations manages silphium's platform integrations. The first
// (and only, in 0.13.0) is DingTalk: it probes the local dws CLI, installs it
// through npm from the Web UI and runs `dws auth login` so the user can
// authorize in the DingTalk authorization page.
package integrations

import "errors"

// DingTalkID is the integration id for DingTalk (dws CLI).
const DingTalkID = "dingtalk"

// Install job states.
const (
	JobIdle      = "idle"
	JobRunning   = "running"
	JobSucceeded = "succeeded"
	JobFailed    = "failed"
)

// Login job states.
const (
	LoginIdle       = "idle"
	LoginStarting   = "starting"
	LoginWaiting    = "waiting"
	LoginAuthorized = "authorized"
	LoginFailed     = "failed"
	LoginCancelled  = "cancelled"
	LoginTimeout    = "timeout"
)

var (
	// ErrNotFound is returned for an unknown integration id.
	ErrNotFound = errors.New("未知集成")
	// ErrDWSMissing is returned when a login is requested before dws is installed.
	ErrDWSMissing = errors.New("未找到 dws，请先下载")
	// ErrNoPendingLogin is returned when cancel is requested without a waiting login.
	ErrNoPendingLogin = errors.New("没有等待中的登录")
	// ErrLogoutFailed is returned when `dws auth logout` fails or times out.
	ErrLogoutFailed = errors.New("退出登录失败")
)

// Account is the DingTalk identity reported by `dws auth status`.
type Account struct {
	Name           string `json:"name"`
	Corp           string `json:"corp"`
	OpenDingTalkID string `json:"open_dingtalk_id"`
	UserID         string `json:"user_id"`
}

// InstallJob is the state of the `npm install -g dingtalk-workspace-cli` job.
type InstallJob struct {
	State      string `json:"state"`
	Message    string `json:"message,omitempty"`
	Output     string `json:"output,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// LoginJob is the state of the `dws auth login` job.
type LoginJob struct {
	State      string `json:"state"`
	URL        string `json:"url,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// Integration is the API view of one platform integration.
type Integration struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Installed   bool    `json:"installed"`
	DWSPath     string  `json:"dws_path,omitempty"`
	Version     string  `json:"version,omitempty"`
	NpmPath     string  `json:"npm_path,omitempty"`
	LoggedIn    bool    `json:"logged_in"`
	Account     Account `json:"account"`
	AuthMessage string  `json:"auth_message,omitempty"`
	// ReauthRequired is true when `dws auth status` still reports logged in
	// (an expired login), but the event listeners are waiting for a fresh
	// authorization. The page then prompts to log in again instead of saying
	// the inbox is ready.
	ReauthRequired bool       `json:"reauth_required,omitempty"`
	Install        InstallJob `json:"install"`
	Login          LoginJob   `json:"login"`
	CheckedAt      string     `json:"checked_at"`
}
