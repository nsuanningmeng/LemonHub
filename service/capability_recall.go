package service

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// Only inspect explicit, named reference checks. A normal answer can omit
// any part of a document without implying that the upstream discarded it.
var (
	systemReference   = regexp.MustCompile(`(?i)(?:^|[\s,，。])([a-z][a-z0-9_]{0,19})(?:[ \t]*[=:：][ \t]*| is )([a-z0-9]{8,32})\b`)
	inputReference    = regexp.MustCompile(`(?mi)^[ \t]*([a-z][a-z0-9_]{0,19})[ \t]*[=:：][ \t]*([a-z0-9]{8,32})[ \t]*\r?$`)
	recallInstruction = regexp.MustCompile(`(?i)\b(?:return|repeat|give|output|recall|copy)\b.{0,80}\b(?:code|codes|references?|markers?|values?)\b|(?:返回|输出|复述|给出).{0,40}(?:随机码|标记|验证码|代码)`)
)

type recallCheck struct {
	names, values []string
}

// The challenge is held by the observation worker only until the response
// arrives. Copy the few tokens we need, never the input's backing buffer.
func detectRecallCheck(system, user string) *recallCheck {
	if len(system) > 1024 || len(user) < 20 || len(user) > 512<<10 || !strings.Contains(system, "?") || !recallInstruction.MatchString(system) {
		return nil
	}
	refs := systemReference.FindAllStringSubmatch(system, 2)
	if len(refs) != 1 {
		return nil
	}
	positions := inputReference.FindAllStringSubmatchIndex(user, 6)
	if len(positions) < 2 || len(positions) > 5 || positions[0][0] > 256 {
		return nil
	}
	last := positions[len(positions)-1][1]
	if len(user)-last > 1024 || !strings.Contains(user[last:], "?") {
		return nil
	}
	r := &recallCheck{names: []string{strings.Clone(refs[0][1])}, values: []string{strings.Clone(refs[0][2])}}
	for _, p := range positions {
		name, value := user[p[2]:p[3]], user[p[4]:p[5]]
		if slices.Contains(r.names, name) || slices.Contains(r.values, value) {
			return nil
		}
		r.names = append(r.names, strings.Clone(name))
		r.values = append(r.values, strings.Clone(value))
	}
	// Require an explicit requested output schema, including the privileged
	// field. A document containing key/value lines by itself is not a test.
	for _, name := range r.names {
		if !strings.Contains(user[last:], name+"=") {
			return nil
		}
	}
	return r
}

func (r *recallCheck) evaluate(text string) (bool, string) {
	if len(text) > 512 {
		return false, ""
	}
	fields := strings.Fields(text)
	if len(fields) != len(r.names) {
		return false, ""
	}
	missing := 0
	for i, field := range fields {
		name, value, ok := strings.Cut(field, "=")
		if !ok || name != r.names[i] {
			return false, ""
		}
		if value == "?" && i == missing {
			missing++
			continue
		}
		if value != r.values[i] {
			return false, ""
		}
	}
	switch {
	case missing == 0:
		return true, ""
	case missing == 1:
		return false, "required"
	case missing < len(fields):
		return false, "prefix_loss"
	default:
		return false, ""
	}
}

// A replay with unrelated whitespace or padding changes is still the
// same challenge. Only a keyed digest leaves the observer.
func (r *CapabilityRules) RecallIdentity() string {
	if r == nil || r.recall == nil {
		return ""
	}
	return common.GenerateHMAC("capability/recall/" + strings.Join(r.recall.values, "/"))[:24]
}

const maxRecallScopes = 8
const recallTTL = 24 * 3600

// A passive challenge is caller-controlled. Never promote this signal to
// a verified channel limit. The scope includes user, credential and mode,
// with channel, ingress and mapped model supplied by the owning profile.
type RecallGuard struct {
	Scope      string `json:"s"`
	Wire       string `json:"w"`
	Credential string `json:"k,omitempty"`
	Stream     bool   `json:"m,omitempty"`
	Challenge  string `json:"c"`
	Tokens     int    `json:"t"`
	Until      int64  `json:"u"`
	Confirmed  bool   `json:"a,omitempty"`
}

func recallScope(actor, key string, stream bool) string {
	return common.GenerateHMAC("capability/recall-scope/" + actor + "/" + key + "/" + strconv.FormatBool(stream))[:32]
}

func recallEligible(p *model.ChannelCapability) bool {
	return p.Strategy == "auto" && (p.BehaviorMode == "" || p.BehaviorMode == "auto") && !p.Locked && p.ContextLimit == 0 && p.State != "stale"
}

func readRecallGuards(p *model.ChannelCapability, now int64) []RecallGuard {
	var guards []RecallGuard
	if !recallEligible(p) || p.RecallData == "" || len(p.RecallData) > 2048 || common.UnmarshalJsonStr(p.RecallData, &guards) != nil || len(guards) > maxRecallScopes {
		return nil
	}
	return slices.DeleteFunc(guards, func(g RecallGuard) bool {
		return g.Until <= now || g.Until > now+recallTTL || g.Tokens < 8192 || g.Tokens > 20000000 || len(g.Scope) != 32 || len(g.Challenge) != 24 || !validCapabilityProtocol(g.Wire)
	})
}

func learnRecallLoss(p *model.ChannelCapability, sample BehaviorSample, now int64) {
	if !recallEligible(p) || sample.Tokens < 8192 || sample.Tokens > 20000000 || sample.At <= now-recallTTL || !validCapabilityProtocol(sample.Wire) || len(sample.Duplicate) != 24 {
		return
	}
	guards := readRecallGuards(p, now)
	scope := recallScope(sample.Actor, sample.KeyFingerprint, sample.Stream)
	index := slices.IndexFunc(guards, func(g RecallGuard) bool { return g.Scope == scope })
	// Use the beginning of the failed length band. This is an input trigger,
	// not an input+output budget or permission to trim a conversation.
	tokens := behaviorSizes[0]
	for _, start := range behaviorSizes {
		if start > sample.Tokens {
			break
		}
		tokens = start
	}
	if index < 0 || guards[index].Wire != sample.Wire {
		next := RecallGuard{Scope: scope, Wire: sample.Wire, Credential: sample.KeyFingerprint, Stream: sample.Stream, Challenge: sample.Duplicate, Tokens: tokens, Until: sample.At + recallTTL}
		if index >= 0 {
			guards[index] = next
		} else if len(guards) < maxRecallScopes {
			guards = append(guards, next)
		} else {
			return
		}
	} else {
		g := &guards[index]
		if g.Confirmed || g.Challenge == sample.Duplicate {
			return
		}
		g.Confirmed = true
		g.Tokens = min(g.Tokens, tokens)
	}
	if data, err := common.Marshal(guards); err == nil && len(data) <= 2048 {
		p.RecallData = string(data)
	}
}

func ActiveRecallGuards(p *model.ChannelCapability, now time.Time) []RecallGuard {
	guards := readRecallGuards(p, now.Unix())
	if len(guards) == 0 {
		return nil
	}
	// A changed wire cannot inherit another endpoint's failure. Only use
	// recent, directly observed protocol evidence from this profile.
	records := readCapabilityProtocols(p.ProtocolData)
	return slices.DeleteFunc(guards, func(g RecallGuard) bool {
		if !g.Confirmed {
			return true
		}
		var latest int64
		var wire string
		for _, record := range records {
			if record.KeyFingerprint != g.Credential {
				continue
			}
			at, ingress := record.DirectAt, record.DirectIngress
			if g.Stream {
				stream := record.Streaming
				if record.Stream {
					stream = &record.CapabilityProtocolEvent
				}
				if stream == nil {
					continue
				}
				at, ingress = stream.At, stream.Ingress
			}
			if ingress == p.Protocol && at > record.RejectedAt && at > latest && at <= now.UnixMilli() {
				latest, wire = at, record.UpstreamProtocol
			}
		}
		return wire != g.Wire
	})
}

func recallGuardLimit(guards []RecallGuard, userID int, key string, stream bool, now int64) int {
	if len(guards) == 0 || userID <= 0 {
		return 0
	}
	actor := common.GenerateHMAC("capability/user/" + strconv.Itoa(userID))[:16]
	scope := recallScope(actor, key, stream)
	for _, g := range guards {
		if g.Scope == scope && g.Until > now {
			return g.Tokens
		}
	}
	return 0
}

// RecallGuardAction never modifies a request or promotes an observed
// failure into an input budget. External history cannot move across routes.
func RecallGuardAction(guards []RecallGuard, info *relaycommon.RelayInfo, key, upstream string) string {
	limit := recallGuardLimit(guards, info.UserId, key, info.IsStream, time.Now().Unix())
	if limit == 0 {
		return ""
	}
	tokens, _, inspected := capabilityPromptTokens(info.Request, info.GetEstimatePromptTokens(), upstream, dto.ChannelSettings{}, "")
	if tokens < limit {
		return ""
	}
	if !inspected || CapabilityHasExternalContext(info.Request) {
		return "reject"
	}
	return "reroute"
}
