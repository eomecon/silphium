package tui

// status is the state word at the left of the live status row.
type status int

const (
	statusIdle status = iota
	statusThinking
	statusTool
	statusApproval
	statusCompacting
)

// String is what the user reads.
func (s status) String() string {
	switch s {
	case statusThinking:
		return "思考中"
	case statusTool:
		return "执行任务"
	case statusApproval:
		return "等确认"
	case statusCompacting:
		return "压缩中"
	default:
		return "空闲"
	}
}
