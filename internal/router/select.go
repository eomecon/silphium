package router

import "github.com/eomecon/silphium/internal/service"

// Candidate is one configured provider/model pair eligible for auto-routing.
type Candidate struct {
	Provider          string
	Model             string
	Billing           string
	Capabilities      []string
	ContextWindow     int
	Quality           int
	Cost              int
	Priority          int
	Order             int
	LatencyMs         int
	Unavailable       bool
	UnavailableReason string
}

// ScoreLine explains one contribution to a candidate's total score.
type ScoreLine struct {
	Factor string `json:"factor"`
	Points int    `json:"points"`
}

// Rejection records why a candidate was filtered out.
type Rejection struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Reason   string `json:"reason"`
}

// Decision is the full, deterministic routing result for one request.
type Decision struct {
	Intent          Intent      `json:"intent"`
	IntentReason    string      `json:"intent_reason"`
	EstimatedTokens int         `json:"estimated_tokens"`
	HasTools        bool        `json:"has_tools,omitempty"`
	Chosen          Candidate   `json:"chosen"`
	Billing         string      `json:"billing,omitempty"`
	BillingClass    string      `json:"billing_class,omitempty"`
	BillingFallback bool        `json:"billing_fallback,omitempty"`
	Score           int         `json:"score"`
	Breakdown       []ScoreLine `json:"breakdown,omitempty"`
	Rejected        []Rejection `json:"rejected,omitempty"`
}

const maxLatencyPenalty = 400

// Pick selects the highest-scoring available candidate. Coding-plan candidates
// form the preferred tier: postpaid candidates are only considered when every
// coding-plan candidate is filtered out (unavailable or over context window).
// Within a tier, lower latency, capabilities, quality, cost and priority decide
// the winner; ties keep the earlier configured candidate.
func Pick(candidates []Candidate, c Classification) (Decision, bool) {
	d := Decision{
		Intent:          c.Intent,
		IntentReason:    c.Reason,
		EstimatedTokens: c.EstimatedTokens,
		HasTools:        c.HasTools,
	}

	hasCodingPlan := false
	eligibleCodingPlan := false
	for _, cand := range candidates {
		if service.BillingClass(cand.Billing) == service.BillingCodingPlan {
			hasCodingPlan = true
			if candidateEligible(cand, c) {
				eligibleCodingPlan = true
			}
		}
	}
	preferredClass := service.BillingPostpaid
	if eligibleCodingPlan {
		preferredClass = service.BillingCodingPlan
	}
	d.BillingClass = preferredClass
	d.BillingFallback = preferredClass == service.BillingPostpaid && hasCodingPlan

	bestScore := 0
	found := false
	for _, cand := range candidates {
		reason := candidateRejection(cand, c)
		if reason != "" {
			d.Rejected = append(d.Rejected, Rejection{
				Provider: cand.Provider,
				Model:    cand.Model,
				Reason:   reason,
			})
			continue
		}
		class := service.BillingClass(cand.Billing)
		if class != preferredClass {
			d.Rejected = append(d.Rejected, Rejection{
				Provider: cand.Provider,
				Model:    cand.Model,
				Reason:   "billing_tier",
			})
			continue
		}
		score, lines := scoreCandidate(cand, c, class)
		if !found || score > bestScore {
			found = true
			bestScore = score
			d.Chosen = cand
			d.Billing = cand.Billing
			d.BillingClass = class
			d.Score = score
			d.Breakdown = lines
		}
	}
	return d, found
}

func candidateEligible(cand Candidate, c Classification) bool {
	return candidateRejection(cand, c) == ""
}

func candidateRejection(cand Candidate, c Classification) string {
	if cand.Unavailable {
		if cand.UnavailableReason != "" {
			return "unavailable:" + cand.UnavailableReason
		}
		return "unavailable"
	}
	if cand.ContextWindow > 0 && c.EstimatedTokens > cand.ContextWindow {
		return "context_window"
	}
	return ""
}

func scoreCandidate(cand Candidate, c Classification, billingClass string) (int, []ScoreLine) {
	total := 0
	lines := make([]ScoreLine, 0, 7)
	add := func(factor string, points int) {
		if points == 0 {
			return
		}
		total += points
		lines = append(lines, ScoreLine{Factor: factor, Points: points})
	}

	if billingClass == service.BillingCodingPlan {
		add("billing:coding_plan", 1000)
	}
	if len(cand.Capabilities) > 0 {
		if capabilityMatches(cand.Capabilities, c.Intent) {
			add("capability:match", 200)
		} else {
			add("capability:mismatch", -150)
		}
	}
	if c.HasTools && containsCapability(cand.Capabilities, service.CapabilityTools) {
		add("capability:tools", 50)
	}
	if cand.LatencyMs > 0 {
		penalty := cand.LatencyMs / 25
		if penalty > maxLatencyPenalty {
			penalty = maxLatencyPenalty
		}
		add("latency", -penalty)
	}
	add("quality", cand.Quality*20)
	add("cost", -cand.Cost*10)
	add("priority", cand.Priority*3)
	return total, lines
}

func capabilityMatches(caps []string, intent Intent) bool {
	switch intent {
	case IntentCode:
		return containsCapability(caps, service.CapabilityCode) || containsCapability(caps, service.CapabilityTools)
	case IntentReasoning:
		return containsCapability(caps, service.CapabilityReasoning)
	case IntentLong:
		return containsCapability(caps, service.CapabilityLongContext)
	default:
		return containsCapability(caps, service.CapabilityChat)
	}
}

func containsCapability(caps []string, want string) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}
