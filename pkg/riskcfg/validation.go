package riskcfg

import (
	"errors"
	"math"
	"net"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
var variables = strings.NewReplacer("{request_id}", "", "{category}", "", "{appeal_url}", "")

func validTemplate(t Template) bool {
	return t == (Template{}) || (t.Status >= 400 && t.Status <= 599 && identifier.MatchString(t.Code) && identifier.MatchString(t.Type) && len(t.Message) <= 2048 && strings.TrimSpace(t.Message) != "" && !strings.ContainsAny(variables.Replace(t.Message), "{}"))
}
func validThreshold(t Threshold) bool {
	return !math.IsNaN(t.Review) && t.Review >= 0 && t.Review <= t.Block && t.Block <= t.Penalty && t.Penalty <= 1
}
func validLimits(l Limits) bool {
	if l.Mode == "disabled" {
		return true
	}
	return (l.Mode == "redis" || l.Mode == "single") && min(l.Business, l.Review, l.Rate, l.Burst) > 0 && max(l.Business, l.Review, l.Rate, l.Burst) <= 1000000
}

func validURL(u *url.URL) bool {
	if u == nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if rawPort := u.Port(); rawPort != "" {
		port, err := strconv.Atoi(rawPort)
		if err != nil || port < 1 || port > 65535 {
			return false
		}
	}
	return u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()
}

// ParseNodeURL shares the same restrictions between publication, probes and
// dispatch. The HTTP transport separately validates the resolved destination.
func ParseNodeURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || !validURL(u) || u.ForceQuery || u.RawPath != "" || strings.Contains(raw, "#") {
		return nil, errors.New("invalid_node_url")
	}
	return u, nil
}

func validNodeField(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// ValidateNode checks an individual candidate before a live probe, even
// when it has not yet been enabled for traffic.
func ValidateNode(n Node) error {
	return validateNode(n, true)
}

func validateNode(n Node, requireSettings bool) error {
	_, urlErr := ParseNodeURL(n.BaseURL)
	if !identifier.MatchString(n.ID) || n.Provider != "omni" && n.Provider != "jev" || urlErr != nil {
		return errors.New("invalid review node ID, provider or endpoint")
	}
	if requireSettings {
		if len(n.Keys) == 0 || len(n.Keys) > 128 || strings.TrimSpace(n.Name) == "" || !validNodeField(n.Model) || !validNodeField(n.Group) || n.Concurrency < 1 || n.Concurrency > 1024 || n.Weight < 1 || n.Weight > 1000 || n.Context < 256 || n.Context > 2000000 || n.TimeoutMS <= 0 || n.TimeoutMS > 300000 || min(n.RPM, n.TPM) < 0 {
			return errors.New("invalid review node settings or missing credentials")
		}
		for _, k := range n.Keys {
			if !validNodeField(k) {
				return errors.New("invalid review credentials")
			}
		}
	}
	return nil
}

func Validate(c Config) error {
	if c.Mode != "observe" && c.Mode != "block" || min(c.WaitMS, c.BackgroundMS) <= 0 || max(c.WaitMS, c.BackgroundMS) > 300000 {
		return errors.New("invalid review mode or deadline")
	}
	if !validLimits(c.Limits) {
		return errors.New("invalid account limits")
	}
	for id, l := range c.Users {
		n, err := strconv.Atoi(id)
		if err != nil || n < 1 || strconv.Itoa(n) != id || !validLimits(l) {
			return errors.New("invalid user limits")
		}
	}
	for name, l := range c.Groups {
		if strings.TrimSpace(name) == "" || !validLimits(l) {
			return errors.New("invalid group limits")
		}
	}
	if min(c.Workers, c.Queue, c.Failures, c.MinSamples, c.CooldownSec, c.ProbeConcurrency, c.Recovery) <= 0 || c.Workers > 1024 || c.Queue > 65536 || c.MaxBytes < 1 || c.QueueBytes < c.MaxBytes || c.QueueBytes > 4<<30 || c.MaxBytes > 128<<20 || c.ProbeConcurrency > 128 || c.CooldownSec > 86400 {
		return errors.New("invalid queue, concurrency or circuit breaker configuration")
	}
	if min(c.RetentionDays, c.CleanupMinutes, c.WindowHours, c.WatchMinutes, c.HighMinutes, c.LowWater) < 1 || max(c.RetentionDays, c.CleanupMinutes, c.WindowHours, c.WatchMinutes, c.HighMinutes) > 1000000 || c.MaxStorageBytes <= 0 || c.MaxStorageBytes > 1<<50 || c.MinFreeBytes < 0 || c.LowWater >= c.HighWater || c.HighWater > 100 || c.HighAt <= 1 || c.DisableAt <= c.HighAt || c.HighMinutes < c.WatchMinutes {
		return errors.New("invalid retention or escalation thresholds")
	}
	if c.WarnAt < 0 || c.WarnAt >= c.DisableAt {
		return errors.New("warning threshold must be zero or below the disable threshold")
	}
	mailVars := strings.NewReplacer("{event_id}", "", "{site_id}", "", "{category}", "", "{appeal_url}", "", "{count}", "", "{time}", "")
	for _, message := range []string{c.WarningMessage, c.DisabledMessage, c.UnbanMessage} {
		if len(message) > 1024 || strings.ContainsAny(mailVars.Replace(message), "{}\x00") {
			return errors.New("invalid risk notification template")
		}
	}
	if c.AdminEmail != "" {
		a, err := mail.ParseAddress(c.AdminEmail)
		if err != nil || a.Address != c.AdminEmail {
			return errors.New("invalid administrator email")
		}
	}
	appeal, err := url.Parse(c.AppealURL)
	if len(c.AppealURL) > 1024 || c.AppealURL != "" && (err != nil || !validURL(appeal)) || !validTemplate(c.Error) || c.Error.Status == 0 {
		return errors.New("invalid appeal URL or error template")
	}
	for key, t := range c.ChannelErrors {
		id, err := strconv.Atoi(key)
		if err != nil || id <= 0 || strconv.Itoa(id) != key || !validTemplate(t) {
			return errors.New("invalid channel template")
		}
	}
	// Emergency stop must remain possible even if the last node has been retired.
	if !c.Enabled {
		return nil
	}
	if len(c.Nodes) > 128 || len(c.Policies) > 64 {
		return errors.New("too many nodes or policies")
	}
	nodes := map[string]Node{}
	for _, n := range c.Nodes {
		if _, exists := nodes[n.ID]; exists {
			return errors.New("duplicate review node")
		}
		if err := validateNode(n, n.Enabled); err != nil {
			return err
		}
		nodes[n.ID] = n
	}
	ids := map[string]bool{}
	for _, p := range c.Policies {
		if !identifier.MatchString(p.ID) || ids[p.ID] || p.Name == "" || !validTemplate(p.Error) || len(p.Directions) > 128 {
			return errors.New("invalid or duplicate policy")
		}
		ids[p.ID] = true
		if err := validatePolicy(p, nodes); err != nil {
			return err
		}
	}
	if !ids[c.DefaultPolicy] {
		return errors.New("select an existing default policy")
	}
	return nil
}

func validatePolicy(p Policy, nodes map[string]Node) error {
	var omni []Node
	jev := false
	seen := map[string]bool{}
	for _, id := range p.Nodes {
		n, ok := nodes[id]
		if !ok || seen[id] {
			return errors.New("unknown or duplicate policy node")
		}
		seen[id] = true
		if !n.Enabled {
			continue
		}
		if n.Provider == "omni" {
			omni = append(omni, n)
		} else {
			jev = true
		}
	}
	enabled := false
	directions := map[string]bool{}
	for _, d := range p.Directions {
		if !identifier.MatchString(d.ID) || directions[d.ID] || d.Name == "" || len(d.Name) > 256 || !validTemplate(d.Error) || d.DisableAt < 0 {
			return errors.New("invalid or duplicate direction")
		}
		directions[d.ID] = true
		if !d.Enabled {
			continue
		}
		enabled = true
		if d.Action != "block" && d.Action != "review" || !validThreshold(d.Omni) || !validThreshold(d.Jev) {
			return errors.New("invalid action or score thresholds")
		}
		provider := p.Provider(d)
		if provider != "omni" && provider != "jev" && provider != "dual" {
			return errors.New("invalid model assignment")
		}
		if provider != "omni" && (!jev || strings.TrimSpace(d.Instructions) == "") {
			return errors.New("Jev requires an enabled node and a question")
		}
		if provider == "jev" {
			continue
		}
		if len(omni) == 0 || len(d.Categories) == 0 {
			return errors.New("Omni requires an enabled node and supported categories. Use Jev for custom directions")
		}
		seenCategories := make(map[string]bool)
		for _, category := range d.Categories {
			if !validNodeField(category) || seenCategories[category] {
				return errors.New("invalid or duplicate Omni category")
			}
			seenCategories[category] = true
			switch category {
			case "sexual", "sexual/minors", "harassment", "harassment/threatening", "hate", "hate/threatening", "self-harm", "self-harm/intent", "self-harm/instructions", "violence", "violence/graphic":
			case "illicit", "illicit/violent":
				if !d.Proxy {
					return errors.New("explicitly acknowledge the review-only illicit proxy")
				}
			default:
				for _, n := range omni {
					u, _ := url.Parse(n.BaseURL)
					if strings.EqualFold(strings.TrimRight(u.Hostname(), "."), "api.openai.com") || !hasExtension(n, category) {
						return errors.New("unsupported Omni category. Select Jev or a verified compatible node")
					}
				}
			}
		}
	}
	if !enabled {
		return errors.New("enable at least one review direction")
	}
	return nil
}
func hasExtension(n Node, category string) bool {
	for _, a := range n.Extensions {
		if a == category {
			return true
		}
	}
	return false
}
