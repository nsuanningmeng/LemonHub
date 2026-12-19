// Package riskcfg defines the versioned gateway risk policy and its wire contracts.
package riskcfg

type Limits struct {
	Mode     string `json:"mode"`
	Business int    `json:"business"`
	Review   int    `json:"review"`
	Rate     int    `json:"rate"`
	Burst    int    `json:"burst"`
}
type Template struct {
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Type    string `json:"type"`
	Message string `json:"message"`
}
type Config struct {
	Version          int64               `json:"version"`
	Enabled          bool                `json:"enabled"`
	Mode             string              `json:"mode"` // block, observe
	WaitMS           int                 `json:"wait_ms"`
	BackgroundMS     int                 `json:"background_ms"`
	Limits           Limits              `json:"limits"`
	Groups           map[string]Limits   `json:"groups"`
	Users            map[string]Limits   `json:"users"`
	DefaultPolicy    string              `json:"default_policy"`
	Policies         []Policy            `json:"policies"`
	Nodes            []Node              `json:"nodes"`
	Error            Template            `json:"error"`
	ChannelErrors    map[string]Template `json:"channel_errors"`
	AppealURL        string              `json:"appeal_url"`
	Workers          int                 `json:"workers"`
	Queue            int                 `json:"queue"`
	QueueBytes       int64               `json:"queue_bytes"`
	MaxBytes         int64               `json:"max_bytes"`
	Failures         int                 `json:"failures"`
	MinSamples       int                 `json:"min_samples"`
	CooldownSec      int                 `json:"cooldown_sec"`
	ProbeConcurrency int                 `json:"probe_concurrency"`
	Recovery         int                 `json:"recovery"`
	WindowHours      int                 `json:"window_hours"`
	WatchMinutes     int                 `json:"watch_minutes"`
	HighMinutes      int                 `json:"high_minutes"`
	HighAt           int                 `json:"high_at"`
	DisableAt        int                 `json:"disable_at"`
	AutoDisable      bool                `json:"auto_disable"`
	NotifyUser       bool                `json:"notify_user"`
	AdminEmail       string              `json:"admin_email"`
	WarnAt           int                 `json:"warn_at"`
	WarningMessage   string              `json:"warning_message"`
	DisabledMessage  string              `json:"disabled_message"`
	UnbanMessage     string              `json:"unban_message"`
	RetentionDays    int                 `json:"retention_days"`
	MaxStorageBytes  int64               `json:"max_storage_bytes"`
	MinFreeBytes     int64               `json:"min_free_bytes"`
	CleanupMinutes   int                 `json:"cleanup_minutes"`
	HighWater        int                 `json:"high_water"`
	LowWater         int                 `json:"low_water"`
}
type Node struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Enabled     bool     `json:"enabled"`
	Provider    string   `json:"provider"` // omni, jev
	BaseURL     string   `json:"base_url"`
	Model       string   `json:"model"`
	Keys        []string `json:"keys"`
	Group       string   `json:"group"`
	Concurrency int      `json:"concurrency"`
	TimeoutMS   int      `json:"timeout_ms"`
	Weight      int      `json:"weight"`
	Context     int      `json:"context"`
	RPM         int      `json:"rpm"`
	TPM         int      `json:"tpm"`
	Extensions  []string `json:"extensions"`
}
type Policy struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Mode            string      `json:"mode"` // omni, jev, split, dual
	OmniCurrentTurn bool        `json:"omni_current_turn,omitempty"`
	Nodes           []string    `json:"nodes"` // explicit allowed IDs
	Directions      []Direction `json:"directions"`
	Error           Template    `json:"error"`
}
type Direction struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Enabled      bool      `json:"enabled"`
	Provider     string    `json:"provider"` // omni, jev, dual
	Categories   []string  `json:"categories"`
	Proxy        bool      `json:"proxy"`
	Instructions string    `json:"instructions"`
	Positive     string    `json:"positive"`
	Negative     string    `json:"negative"`
	Omni         Threshold `json:"omni"`
	Jev          Threshold `json:"jev"`
	Action       string    `json:"action"` // block or review
	AutoPenalty  bool      `json:"auto_penalty"`
	Count        bool      `json:"count"`
	DisableAt    int       `json:"disable_at"`
	Error        Template  `json:"error"`
}
type Threshold struct {
	Review  float64 `json:"review"`
	Block   float64 `json:"block"`
	Penalty float64 `json:"penalty"`
}
type Score struct {
	Cached bool `json:"cached,omitempty"`
	// Start and End refer to the selected turn only when this flag is set.
	OmniCurrentTurn bool `json:"omni_current_turn,omitempty"`
	// Endpoints stay relative to the source before omitting the middle.
	OmniOmittedBytes int     `json:"omni_omitted_bytes,omitempty"`
	Direction        string  `json:"direction"`
	Node             string  `json:"node"`
	Model            string  `json:"model"`
	Provider         string  `json:"provider"`
	Category         string  `json:"category"`
	Value            float64 `json:"value"`
	Start            int     `json:"start"`
	End              int     `json:"end"`
}
type Result struct {
	Result     string   `json:"result"`
	Reason     string   `json:"reason"`
	Direction  string   `json:"direction"`
	Scores     []Score  `json:"scores"`
	Hits       []string `json:"hits"`
	Penalties  []string `json:"penalties"`
	Missing    []string `json:"missing"`
	DurationMS int64    `json:"duration_ms"`
}
type Event struct {
	SiteID           int    `json:"site_id" gorm:"index:idx_risk_site_time,priority:1"`
	UserID           int    `json:"user_id" gorm:"index"`
	Username         string `json:"username"`
	RequestID        string `json:"request_id" gorm:"size:128;uniqueIndex"`
	ChannelID        int    `json:"channel_id"`
	Model            string `json:"model" gorm:"type:text"`
	Path             string `json:"path" gorm:"type:text"`
	Mode             string `json:"mode"`
	Policy           string `json:"policy"`
	Version          int64  `json:"version"`
	ExemptionVersion int64  `json:"exemption_version"`
	Result           string `json:"result" gorm:"size:32;index"`
	Reason           string `json:"reason" gorm:"type:text"`
	Node             string `json:"node" gorm:"type:text"`
	Direction        string `json:"direction" gorm:"type:text"`
	DurationMS       int64  `json:"duration_ms"`
	AdmittedAt       int64  `json:"admitted_at"` // all timestamps in this struct Unix ms
	StartedAt        int64  `json:"started_at" gorm:"index:idx_risk_site_time,priority:2"`
	Deadline         int64  `json:"deadline"`
	DecidedAt        int64  `json:"decided_at"`
	SentAt           int64  `json:"sent_at"`
	Details          Result `json:"details" gorm:"serializer:json"`
	Rules            Policy `json:"rules" gorm:"serializer:json"`
}

func (p Policy) Provider(d Direction) string {
	if p.Mode == "split" {
		return d.Provider
	}
	return p.Mode
}

// The two votes for a dual direction must refer to the same text, even
// when a temporary outage leaves only one of the providers available.
func (p Policy) UsesOmniCurrentTurn() bool {
	if !p.OmniCurrentTurn {
		return false
	}
	hasOmni := false
	for _, d := range p.Directions {
		if !d.Enabled {
			continue
		}
		switch p.Provider(d) {
		case "dual":
			return false
		case "omni":
			hasOmni = true
		}
	}
	return hasOmni
}

func (cfg Config) Policy(id string) (Policy, bool) {
	if id == "" {
		id = cfg.DefaultPolicy
	}
	for _, p := range cfg.Policies {
		if p.ID == id {
			return p, true
		}
	}
	return Policy{}, false
}
