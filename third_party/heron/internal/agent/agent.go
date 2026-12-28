package agent

import "os"
import "github.com/eomecon/heron/internal/jsonx"
import "regexp"
import "strconv"
import "strings"
import "time"
import "github.com/eomecon/heron/internal/env"
import "github.com/eomecon/heron/internal/flow"
import "github.com/eomecon/heron/internal/msg"

// Model is the transport contract: stateless, returns one message.
type Model interface {
	Query(msgs []msg.Message) (msg.Message, error)
	Name() string
	TemplateVars() map[string]any
	Serialize() map[string]any
}

// Environment is the action executor contract.
type Environment interface {
	Execute(action map[string]any) env.Output
	TemplateVars() map[string]any
	Serialize() map[string]any
}

// Settings is the loop budget and behavior knobs.
type Settings struct {
	SystemTemplate       string
	InstanceTemplate     string
	StepLimit            int
	CostLimit            float64
	WallTimeLimit        int
	MaxConsecutiveFmtErr int
	FormatErrorTemplate  string
	OutputPath           string
	Mode                 string
	WhitelistActions     []string
	ConfirmExit          bool
	// AbortOnConfirmReject makes a rejected Confirm stop the loop with a
	// terminal ConfirmRejected exit (carrying the rejection reason) instead of
	// handing the rejection back to the model. Default false keeps the CLI's
	// existing behavior; the library sets it true for ModeConfirm.
	AbortOnConfirmReject bool
	// ActionProtocol is "toolcall" (default) or "text".
	ActionProtocol string
	// ActionPattern overrides the text-protocol regex.
	ActionPattern string
}

// Agent owns the loop state: messages, cost, call count.
type Agent struct {
	cfg    Settings
	Mdl    Model
	Env    Environment
	Parser ActionParser
	Msgs   []msg.Message

	Cost      float64
	NCalls    int
	FmtErrors int
	started   time.Time

	// SaveError records why the last trajectory write failed, if it did.
	// It is surfaced in the serialized data so a lost trajectory is visible
	// instead of silent.
	SaveError string

	// Hooks let the CLI observe and intervene without forking the loop.
	OnMessage func(m msg.Message)
	Confirm   func(commands []string) (bool, string)
	OnExitAsk func(submission string) (string, bool)
	// HumanPrompt supplies a command in human mode. Returning ok=false stops.
	HumanPrompt func() (string, bool)
}

// New builds an agent with the given settings. The default action protocol is
// native tool calls; call SetParser to switch to the text protocol.
func New(cfg Settings, mdl Model, environment Environment) *Agent {
	return &Agent{
		cfg:     cfg,
		Mdl:     mdl,
		Env:     environment,
		Parser:  ToolcallParser{},
		Msgs:    []msg.Message{},
		started: time.Now(),
	}
}

// Task runs the loop until an exit message lands. It returns the exit extra dict.
func (a *Agent) Task(task string, extraVars map[string]any) map[string]any {
	a.Msgs = nil
	vars := a.templateVars()
	for k, v := range extraVars {
		vars[k] = v
	}
	vars["task"] = task

	a.add(msg.NewMessage("system", render(a.cfg.SystemTemplate, vars), nil))
	a.add(msg.NewMessage("user", render(a.cfg.InstanceTemplate, vars), nil))

	for {
		err := a.step()
		if err == nil {
			a.FmtErrors = 0
		} else {
			msgs := flow.MessagesOf(err)
			if flow.IsFormatError(err) {
				// The call was billed before parsing failed, so charge it here.
				if len(msgs) > 0 {
					a.Cost += msg.Message(msgs[0]).ExtraFloat("cost")
				}
				a.FmtErrors++
				if a.cfg.MaxConsecutiveFmtErr > 0 && a.FmtErrors >= a.cfg.MaxConsecutiveFmtErr {
					a.addAll(msgs)
					// exit_status must live under extra: that is what run() returns.
					exit := msg.NewMessage("exit", "RepeatedFormatError", nil).
						WithExtra("exit_status", "RepeatedFormatError").
						WithExtra("submission", "")
					a.add(exit)
				} else {
					a.addAll(msgs)
				}
			} else if len(msgs) > 0 {
				a.addAll(msgs)
			} else {
				a.add(msg.NewMessage("exit", err.Error(), nil).
					WithExtra("exit_status", "Error").
					WithExtra("submission", ""))
			}
		}
		if _, err := a.Save(a.cfg.OutputPath); err != nil {
			// A lost trajectory is not the same as a failed task: keep the
			// original exit status but record why the file is missing.
			a.SaveError = err.Error()
		}
		if a.last().Role() == "exit" {
			break
		}
	}
	return a.last().Extra()
}

// step queries the model, then runs the actions it asked for.
func (a *Agent) step() error {
	m, err := a.query()
	if err != nil {
		return err
	}
	return a.executeActions(m)
}

func (a *Agent) query() (msg.Message, error) {
	// Human mode never calls the model: the person types the command, and the
	// loop keeps its usual execute/observe behavior. This mirrors upstream,
	// where query() is overridden to inject a user-issued action.
	if a.cfg.Mode == "human" && a.HumanPrompt != nil {
		command, ok := a.HumanPrompt()
		if !ok || command == "" {
			// A finished session must append an exit message: only role "exit"
			// stops the loop, so a bare interruption would spin forever.
			return nil, flow.NewSubmitted(a.lastSubmission())
		}
		m := msg.NewMessage("user", "User command: \n```bash\n"+command+"\n```", nil)
		m = m.WithExtra("actions", []map[string]any{{"command": command}})
		a.add(m)
		return m, nil
	}

	if a.cfg.StepLimit > 0 && a.NCalls >= a.cfg.StepLimit {
		return nil, flow.NewLimitsExceeded("step limit " + strconv.Itoa(a.cfg.StepLimit) + " reached")
	}
	if a.cfg.CostLimit > 0 && a.Cost >= a.cfg.CostLimit {
		return nil, flow.NewLimitsExceeded("cost limit $" + strconv.FormatFloat(a.cfg.CostLimit, 'f', 2, 64) + " reached")
	}
	if a.cfg.WallTimeLimit > 0 && int(time.Since(a.started).Seconds()) >= a.cfg.WallTimeLimit {
		return nil, flow.NewTimeExceeded("wall time limit " + strconv.Itoa(a.cfg.WallTimeLimit) + "s reached")
	}

	a.NCalls++
	m, err := a.Mdl.Query(a.Msgs)
	if err != nil {
		return nil, err
	}
	a.Cost += m.ExtraFloat("cost")

	// Parse before recording the turn. Upstream drops an unusable reply from the
	// trajectory entirely: only the corrective message is kept, so a broken
	// assistant turn cannot poison later context.
	actions, fmtErr := a.Parser.Parse(m)
	if fmtErr != "" {
		text := render(a.cfg.FormatErrorTemplate, map[string]any{"error": fmtErr})
		corrective := a.Parser.ErrorMsg(text)
		corrective.Extra()["cost"] = m.ExtraFloat("cost")
		return nil, flow.NewFormatErrorWithMsg(corrective)
	}
	m = m.WithExtra("actions", actions)
	a.add(m)
	return m, nil
}

// executeActions runs the actions attached to a message.
// Human-issued commands skip the confirmation prompt: the person typed them.
func (a *Agent) executeActions(m msg.Message) error {
	actions, _ := m.Extra()["actions"].([]map[string]any)
	if len(actions) == 0 {
		return nil
	}
	commands := make([]string, 0, len(actions))
	for _, act := range actions {
		c, _ := act["command"].(string)
		commands = append(commands, c)
	}
	if a.shouldConfirm(commands, m.Role()) {
		ok, note := a.Confirm(commands)
		if !ok {
			if a.cfg.AbortOnConfirmReject {
				return flow.NewConfirmRejected(note)
			}
			return flow.NewUserInterruption("Commands not executed. The user rejected your commands with the following message: " + note)
		}
	}
	for _, act := range actions {
		out := a.Env.Execute(act)
		obs := a.Parser.Observe(act, map[string]any{
			"output":         out.Output,
			"returncode":     out.Returncode,
			"exception_info": out.ExceptionInfo,
		})
		a.add(obs)
		if submission, finished := env.CheckFinished(out); finished {
			// confirm_exit lets a human keep the session alive with a new task.
			if a.cfg.ConfirmExit && a.OnExitAsk != nil {
				if next, quit := a.OnExitAsk(submission); !quit {
					a.add(msg.NewMessage("user", next, nil))
					return nil
				}
			}
			return flow.NewSubmitted(submission)
		}
	}
	return nil
}

func (a *Agent) shouldConfirm(commands []string, role string) bool {
	if a.cfg.Mode != "confirm" || a.Confirm == nil {
		return false
	}
	// A human typed these; asking them to confirm their own command is noise.
	if role == "user" {
		return false
	}
	for _, c := range commands {
		matched := false
		for _, p := range a.cfg.WhitelistActions {
			if globMatch(p, c) {
				matched = true
			}
		}
		if !matched {
			return true
		}
	}
	return false
}

// globMatch supports a leading/trailing * and treats the rest literally.
func globMatch(pattern, s string) bool {
	if pattern == ".*" || pattern == "*" {
		return true
	}
	prefix := strings.HasPrefix(pattern, "*")
	suffix := strings.HasSuffix(pattern, "*")
	core := strings.TrimSuffix(strings.TrimPrefix(pattern, "*"), "*")
	switch {
	case prefix && suffix:
		return strings.Contains(s, core)
	case prefix:
		return strings.HasSuffix(strings.TrimSpace(s), core)
	case suffix:
		return strings.HasPrefix(strings.TrimSpace(s), core)
	}
	return strings.TrimSpace(s) == pattern
}

func (a *Agent) templateVars() map[string]any {
	vars := map[string]any{
		"n_model_calls":   a.NCalls,
		"model_cost":      a.Cost,
		"elapsed_seconds": int(time.Since(a.started).Seconds()),
		"step_limit":      a.cfg.StepLimit,
		"cost_limit":      a.cfg.CostLimit,
	}
	for k, v := range a.Env.TemplateVars() {
		vars[k] = v
	}
	for k, v := range a.Mdl.TemplateVars() {
		vars[k] = v
	}
	return vars
}

func (a *Agent) add(m msg.Message) {
	a.Msgs = append(a.Msgs, m)
	if a.OnMessage != nil {
		a.OnMessage(m)
	}
}

func (a *Agent) addAll(msgs []map[string]any) {
	for _, raw := range msgs {
		a.add(msg.Message(raw))
	}
}

// lastSubmission returns the most recent submission text, if any.
// Human mode uses it so quitting after a submit keeps the result.
func (a *Agent) lastSubmission() string {
	sub, _ := a.last().Extra()["submission"].(string)
	return sub
}

func (a *Agent) last() msg.Message {
	if len(a.Msgs) == 0 {
		return msg.Message{}
	}
	return a.Msgs[len(a.Msgs)-1]
}

// Serialize builds the trajectory dict in the upstream 1.1 shape.
func (a *Agent) Serialize() map[string]any {
	ex := a.last().Extra()
	agentInfo := map[string]any{
		"model_stats": map[string]any{
			"instance_cost": a.Cost,
			"api_calls":     a.NCalls,
		},
		"config": map[string]any{
			"agent": map[string]any{
				"step_limit":                    a.cfg.StepLimit,
				"cost_limit":                    a.cfg.CostLimit,
				"wall_time_limit_seconds":       a.cfg.WallTimeLimit,
				"max_consecutive_format_errors": a.cfg.MaxConsecutiveFmtErr,
				"output_path":                   a.cfg.OutputPath,
				"mode":                          a.cfg.Mode,
			},
			"agent_type": "heron/internal/agent.Agent",
		},
		"heron_version": "0.1.0",
		"exit_status":   ex["exit_status"],
		"submission":    ex["submission"],
	}
	if a.SaveError != "" {
		agentInfo["save_error"] = a.SaveError
	}

	out := map[string]any{
		"info":              agentInfo,
		"messages":          a.Msgs,
		"trajectory_format": "mini-swe-agent-1.1",
	}
	deepMerge(out, a.Mdl.Serialize())
	deepMerge(out, a.Env.Serialize())
	return out
}

// Save writes the trajectory when a path is configured.
// It returns the serialized data and any write error, so callers can report
// a lost trajectory instead of silently dropping it.
func (a *Agent) Save(path string) (map[string]any, error) {
	data := a.Serialize()
	if path == "" {
		return data, nil
	}
	raw, err := jsonx.MarshalIndent(data, "", "  ")
	if err != nil {
		return data, err
	}
	if i := strings.LastIndex(path, "/"); i > 0 {
		if e := os.MkdirAll(path[:i], 0o755); e != nil {
			return data, e
		}
	}
	if e := os.WriteFile(path, raw, 0o644); e != nil {
		return data, e
	}
	return data, nil
}

// deepMerge merges src into dst, recursing on maps.
func deepMerge(dst, src map[string]any) {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			if dv, ok2 := dst[k].(map[string]any); ok2 {
				deepMerge(dv, sv)
				continue
			}
		}
		dst[k] = v
	}
}

// render fills {{key}} and ${key} slots in a prompt template.
// Both forms are accepted because XGo compiles ${...} inside raw strings, so
// templates may need {{...}}.
//
// Substitution is SINGLE PASS: the replacement text is never rescanned. That
// matters because a task body may legitimately contain {{...}} (code samples,
// issue text) and a second pass would corrupt it.
func render(tpl string, vars map[string]any) string {
	if tpl == "" {
		return ""
	}
	return slotPattern.ReplaceAllStringFunc(tpl, func(slot string) string {
		var key string
		if strings.HasPrefix(slot, "{{") {
			key = strings.TrimSuffix(strings.TrimPrefix(slot, "{{"), "}}")
		} else {
			key = strings.TrimSuffix(strings.TrimPrefix(slot, "${"), "}")
		}
		v, ok := vars[key]
		if !ok {
			// Unknown slots stay as-is so a typo is visible, not silently empty.
			return slot
		}
		return toText(v)
	})
}

// slotPattern matches both accepted placeholder forms.
var slotPattern = regexp.MustCompile(`\{\{[A-Za-z0-9_.]+\}\}|\$\{[A-Za-z0-9_.]+\}`)

func toText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case bool:
		return strconv.FormatBool(t)
	}
	b, err := jsonx.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
