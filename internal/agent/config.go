package agent

import (
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/manprint/pglens/internal/check"
)

// Config is the top-level agent configuration.
type Config struct {
	Server       ServerConfig   `yaml:"server"`
	IdentityPath string         `yaml:"identity_path"`
	PushInterval string         `yaml:"push_interval"` // string to parse duration
	Buffer       BufferConfig   `yaml:"buffer"`
	Targets      []TargetConfig `yaml:"targets"`
	Checks       ChecksConfig   `yaml:"checks"`
	Commands     CommandsConfig `yaml:"commands"`
	Host         HostConfig     `yaml:"host"`

	// Parsed versions for convenience
	parsedPushInterval   time.Duration
	parsedBufferMaxSize  int64
	parsedBufferMaxAge   time.Duration
	parsedCheckIntervals map[string]time.Duration
	parsedHostInterval   time.Duration
}

// ServerConfig configures the server connection.
type ServerConfig struct {
	URL       string `yaml:"url"`
	Token     string `yaml:"token"`
	TokenFile string `yaml:"token_file"`
}

// BufferConfig configures the disk buffer.
type BufferConfig struct {
	Path    string `yaml:"path"`
	MaxSize string `yaml:"max_size"` // "512MiB" etc
	MaxAge  string `yaml:"max_age"`  // "6h" etc
}

// TargetConfig is a single PostgreSQL target to monitor.
type TargetConfig struct {
	Name                string          `yaml:"name"`
	DSN                 string          `yaml:"dsn"`
	ClusterName         string          `yaml:"cluster_name"`
	Databases           DatabasesConfig `yaml:"databases"`
	HostLocal           *bool           `yaml:"host_local"`
	AllowExplainAnalyze bool            `yaml:"allow_explain_analyze"`
	AllowSignal         bool            `yaml:"allow_signal"`
}

// CommandsConfig controls the agent-side command channel. Enabled defaults to
// true; setting it explicitly to false makes the agent strictly read-only by
// stopping command polling entirely.
type CommandsConfig struct {
	Enabled *bool `yaml:"enabled"`
}

type HostConfig struct {
	Enabled   *bool               `yaml:"enabled"`
	Interval  string              `yaml:"interval"`
	ProcPath  string              `yaml:"proc_path"`
	SysPath   string              `yaml:"sys_path"`
	Processes HostProcessesConfig `yaml:"processes"`
}

// HostProcessesConfig is host.processes: per-process CPU, memory and I/O of
// the PostgreSQL processes of each host-local target.
type HostProcessesConfig struct {
	Enabled *bool `yaml:"enabled"`
	TopN    *int  `yaml:"top_n"`
}

// DefaultHostProcessesTopN is host.processes.top_n when unset.
const DefaultHostProcessesTopN = 20

// HostProcessesEnabled is host.processes.enabled (default true), effective
// only when host metrics are on.
func (c *Config) HostProcessesEnabled() bool {
	return c.HostEnabled() && (c.Host.Processes.Enabled == nil || *c.Host.Processes.Enabled)
}

// HostProcessesTopN is host.processes.top_n after validation.
func (c *Config) HostProcessesTopN() int {
	if c.Host.Processes.TopN == nil {
		return DefaultHostProcessesTopN
	}
	return *c.Host.Processes.TopN
}

func (c *Config) HostEnabled() bool              { return c.Host.Enabled == nil || *c.Host.Enabled }
func (c *Config) CommandsEnabled() bool          { return c.Commands.Enabled == nil || *c.Commands.Enabled }
func (c *Config) GetHostInterval() time.Duration { return c.parsedHostInterval }
func (c *Config) HostProcPath() string {
	if c.Host.ProcPath != "" {
		return c.Host.ProcPath
	}
	if p := os.Getenv("HOST_PROC"); p != "" {
		return p
	}
	return "/proc"
}
func (c *Config) HostSysPath() string {
	if c.Host.SysPath != "" {
		return c.Host.SysPath
	}
	if p := os.Getenv("HOST_SYS"); p != "" {
		return p
	}
	return "/sys"
}
func TargetIsLocal(t TargetConfig) bool {
	if t.HostLocal != nil {
		return *t.HostLocal
	}
	u, err := url.Parse(t.DSN)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "" {
		h = u.Query().Get("host")
	}
	if strings.HasPrefix(h, "/") {
		return true
	}
	switch strings.ToLower(h) {
	case "", "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

// DatabasesConfig configures which databases to monitor.
type DatabasesConfig struct {
	Include []string `yaml:"include"`
	Exclude []string `yaml:"exclude"`
	Max     int      `yaml:"max"`
}

// maxTopN is the largest checks.<name>.top_n that validation accepts. The
// shipped configs use 50, and the cap keeps a typo from sizing a check's
// series budget to millions.
const maxTopN = 1000

// ChecksConfig configures per-check overrides.
type ChecksConfig map[string]CheckConfig

// CheckConfig is a single check's configuration.
type CheckConfig struct {
	Interval string `yaml:"interval"`
	TopN     int    `yaml:"top_n"` // for every check that takes a top-N budget
	// ByApplication (activity) is nil unless the key is set: nil means on, and
	// only an explicit false turns the per-application counts off.
	ByApplication *bool `yaml:"by_application,omitempty"`
	// SessionQueryText (locks) is nil unless the key is set: nil means off.
	// Only an explicit true ships the raw text of the sampled sessions.
	SessionQueryText *bool `yaml:"session_query_text,omitempty"`
	// Enabled is nil (the check's default) unless explicitly set; only the
	// samplers of switchableChecks consult it (SYS-ASH-002: disabling "ash" must
	// produce no metrics_ash rows, no error, and an explicit "enabled": false
	// from the API — never an empty result indistinguishable from an idle
	// database).
	Enabled *bool `yaml:"enabled"`
	// Dimensions (ash only) lists the text dimensions the sampler keeps: nil
	// keeps all five, an empty list turns them all off.
	Dimensions *[]string `yaml:"dimensions,omitempty"`
	// The keys below belong to checks.logs only (see config_logs.go).
	Source              string `yaml:"source,omitempty"`
	Path                string `yaml:"path,omitempty"`
	StatementText       *bool  `yaml:"statement_text,omitempty"`
	PlanParameters      *bool  `yaml:"plan_parameters,omitempty"`
	MaxBytesPerInterval int64  `yaml:"max_bytes_per_interval,omitempty"`
	StatePath           string `yaml:"state_path,omitempty"`
}

// ASH text dimensions accepted by checks.ash.dimensions.
const (
	ASHDimUsename         = "usename"
	ASHDimClientAddr      = "client_addr"
	ASHDimApplicationName = "application_name"
	// ASHDimService and ASHDimEndpoint come from the sqlcommenter tags at the
	// end of the statement (internal/sqltag).
	ASHDimService  = "service"
	ASHDimEndpoint = "endpoint"
)

// ASHDimensions resolves checks.ash.dimensions: all on when the key is unset,
// otherwise on only for the listed names.
func (c CheckConfig) ASHDimensions() (usename, clientAddr, applicationName bool) {
	if c.Dimensions == nil {
		return true, true, true
	}
	for _, d := range *c.Dimensions {
		switch d {
		case ASHDimUsename:
			usename = true
		case ASHDimClientAddr:
			clientAddr = true
		case ASHDimApplicationName:
			applicationName = true
		}
	}
	return usename, clientAddr, applicationName
}

// ASHTagDimensions resolves the two tag dimensions of checks.ash.dimensions:
// both on when the key is unset, otherwise on only when listed.
func (c CheckConfig) ASHTagDimensions() (service, endpoint bool) {
	if c.Dimensions == nil {
		return true, true
	}
	for _, d := range *c.Dimensions {
		switch d {
		case ASHDimService:
			service = true
		case ASHDimEndpoint:
			endpoint = true
		}
	}
	return service, endpoint
}

// ByApplicationEnabled resolves checks.activity.by_application: on unless the
// key is explicitly false.
func (c CheckConfig) ByApplicationEnabled() bool {
	return c.ByApplication == nil || *c.ByApplication
}

// SessionQueryTextEnabled resolves checks.locks.session_query_text: off unless
// the key is explicitly true.
func (c CheckConfig) SessionQueryTextEnabled() bool {
	return c.SessionQueryText != nil && *c.SessionQueryText
}

// LoadConfig loads the configuration from a YAML file, applying environment overrides.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	cfg := &Config{}
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true) // strict: unknown fields are errors
	if err := decoder.Decode(cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	// Apply environment overrides
	if url := os.Getenv("PGLENS_SERVER_URL"); url != "" {
		cfg.Server.URL = url
	}
	if token := os.Getenv("PGLENS_BOOTSTRAP_TOKEN"); token != "" {
		cfg.Server.Token = token
	}
	if tokenFile := os.Getenv("PGLENS_BOOTSTRAP_TOKEN_FILE"); tokenFile != "" {
		cfg.Server.TokenFile = tokenFile
	}

	// Read token from file if specified
	if cfg.Server.TokenFile != "" && cfg.Server.Token == "" {
		tokenData, err := os.ReadFile(cfg.Server.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("read token file: %w", err)
		}
		cfg.Server.Token = strings.TrimSpace(string(tokenData))
	}

	// Validate and set defaults
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	for _, w := range cfg.checkWarnings() {
		log.Printf("agent config: %s", w)
	}

	return cfg, nil
}

// switchableChecks are the entries of checks that enabled turns on or off. They
// run on loops of their own; every other check runs on the scheduler.
var switchableChecks = map[string]bool{"ash": true, "watch": true, LogsCheck: true}

// checkWarnings lists the keys under checks that change nothing: a name no
// check has, or a key its check does not read. They are warnings and not
// errors, so an agent that started before still starts, but a typo such as
// table_stat no longer passes for a configured check.
func (c *Config) checkWarnings() []string {
	registered := map[string]check.Check{}
	for _, ck := range check.All() {
		registered[ck.Name()] = ck
	}
	names := make([]string, 0, len(c.Checks))
	for name := range c.Checks {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []string
	for _, name := range names {
		cfg := c.Checks[name]
		ck, known := registered[name]
		if !known && !switchableChecks[name] {
			out = append(out, fmt.Sprintf("checks.%s: no check has this name, so the entry is ignored", name))
			continue
		}
		ignored := func(key, where string) {
			out = append(out, fmt.Sprintf("checks.%s.%s is ignored: %s", name, key, where))
		}
		if cfg.Enabled != nil && !switchableChecks[name] {
			ignored("enabled", "only checks.ash, checks.logs and checks.watch can be turned on or off")
		}
		if cfg.Interval != "" && name == "watch" {
			ignored("interval", "the watcher runs with the activity sampler, at checks.ash.interval")
		}
		if cfg.ByApplication != nil && name != "activity" {
			ignored("by_application", "only checks.activity reads it")
		}
		if cfg.SessionQueryText != nil && name != "locks" {
			ignored("session_query_text", "only checks.locks reads it")
		}
		if _, ok := ck.(check.TopNConfigurable); cfg.TopN > 0 && !ok {
			ignored("top_n", "the check has no top-N budget")
		}
	}
	return out
}

// isLoopbackHost reports whether host names this machine.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// validate performs strict validation on the configuration.
func (c *Config) validate() error {
	if c.Server.URL == "" {
		return fmt.Errorf("validation: server.url is required")
	}
	// The push path is appended to this URL, so a trailing slash would make
	// the request //api/v1/push, which the server does not route.
	c.Server.URL = strings.TrimRight(c.Server.URL, "/")
	// The bearer token goes with every push, command poll and result, so over
	// plain http it crosses the network unencrypted. That stays allowed, since
	// the shipped examples run over http inside a private network, but it is
	// logged. A loopback host never leaves the machine, so it is not.
	if u, err := url.Parse(c.Server.URL); err == nil && u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		log.Printf("agent config: server.url host %s is reached over plain http, so the bearer token is sent unencrypted", u.Hostname())
	}
	if c.Server.Token == "" && c.Server.TokenFile == "" {
		return fmt.Errorf("validation: server.token or server.token_file is required")
	}
	if c.IdentityPath == "" {
		return fmt.Errorf("validation: identity_path is required")
	}

	// Parse and validate push_interval
	if c.PushInterval == "" {
		c.parsedPushInterval = 15 * time.Second
	} else {
		d, err := time.ParseDuration(c.PushInterval)
		if err == nil && d <= 0 {
			err = fmt.Errorf("must be greater than zero")
		}
		if err == nil && d >= maxPushInterval {
			err = fmt.Errorf("must be less than %s, after which the server counts a target as down", maxPushInterval)
		}
		if err != nil {
			return fmt.Errorf("validation: push_interval: %w", err)
		}
		c.parsedPushInterval = d
	}

	// Validate buffer config
	if c.Buffer.Path == "" {
		return fmt.Errorf("validation: buffer.path is required")
	}
	c.parsedBufferMaxSize = 512 * 1024 * 1024
	if c.Buffer.MaxSize != "" {
		size, err := parseByteSize(c.Buffer.MaxSize)
		if err != nil {
			return fmt.Errorf("validation: buffer.max_size: %w", err)
		}
		c.parsedBufferMaxSize = size
	}
	c.parsedBufferMaxAge = 6 * time.Hour
	if c.Buffer.MaxAge != "" {
		age, err := time.ParseDuration(c.Buffer.MaxAge)
		if err != nil || age <= 0 {
			if err == nil {
				err = fmt.Errorf("must be greater than zero")
			}
			return fmt.Errorf("validation: buffer.max_age: %w", err)
		}
		c.parsedBufferMaxAge = age
	}
	c.parsedCheckIntervals = make(map[string]time.Duration, len(c.Checks))
	c.parsedHostInterval = 30 * time.Second
	if c.Host.Interval != "" {
		d, err := time.ParseDuration(c.Host.Interval)
		if err != nil || d <= 0 {
			if err == nil {
				err = fmt.Errorf("must be greater than zero")
			}
			return fmt.Errorf("validation: host.interval: %w", err)
		}
		c.parsedHostInterval = d
	}
	if n := c.Host.Processes.TopN; n != nil && (*n < 1 || *n > 100) {
		return fmt.Errorf("validation: host.processes.top_n: %d is outside 1-100", *n)
	}
	if c.Host.ProcPath == "" {
		c.Host.ProcPath = c.HostProcPath()
	}
	if c.Host.SysPath == "" {
		c.Host.SysPath = c.HostSysPath()
	}
	for name, check := range c.Checks {
		if check.Interval != "" {
			interval, err := time.ParseDuration(check.Interval)
			if err != nil || interval <= 0 {
				if err == nil {
					err = fmt.Errorf("must be greater than zero")
				}
				return fmt.Errorf("validation: checks.%s.interval: %w", name, err)
			}
			c.parsedCheckIntervals[name] = interval
		}
		// The cardinality selector keeps up to 2*top_n keys per scope, so an
		// unbounded value would let one check hold as many series as it asks.
		if check.TopN < 0 || check.TopN > maxTopN {
			return fmt.Errorf("validation: checks.%s.top_n must be between 0 and %d", name, maxTopN)
		}
		if err := validateLogKeys(name, check); err != nil {
			return err
		}
		if check.Dimensions != nil {
			if name != "ash" {
				return fmt.Errorf("validation: checks.%s.dimensions: only checks.ash takes dimensions", name)
			}
			for _, d := range *check.Dimensions {
				switch d {
				case ASHDimUsename, ASHDimClientAddr, ASHDimApplicationName, ASHDimService, ASHDimEndpoint:
				default:
					return fmt.Errorf("checks.ash.dimensions: unknown dimension %q", d)
				}
			}
		}
	}

	// Validate targets
	if len(c.Targets) == 0 {
		return fmt.Errorf("validation: targets is required and must not be empty")
	}
	seenTargets := make(map[string]int, len(c.Targets))
	for i, t := range c.Targets {
		if t.Name == "" {
			return fmt.Errorf("validation: targets[%d].name is required", i)
		}
		// The target name keys the pending results and the envelope instances.
		// Two targets with one name would share a bucket, so each instance
		// would carry the other's results.
		if first, dup := seenTargets[t.Name]; dup {
			return fmt.Errorf("validation: targets[%d].name %q duplicates targets[%d].name", i, t.Name, first)
		}
		seenTargets[t.Name] = i
		if t.DSN == "" {
			return fmt.Errorf("validation: targets[%d].dsn is required", i)
		}
		// Try to parse DSN to catch obvious issues
		if !strings.HasPrefix(t.DSN, "postgres://") && !strings.HasPrefix(t.DSN, "postgresql://") {
			return fmt.Errorf("validation: targets[%d].dsn must start with postgres:// or postgresql://", i)
		}
		// Validate Max databases
		if t.Databases.Max < 0 {
			return fmt.Errorf("validation: targets[%d].databases.max must be >= 0", i)
		}
		if _, err := compilePatterns(t.Databases.Include); err != nil {
			return fmt.Errorf("validation: targets[%d].databases.include: %w", i, err)
		}
		if _, err := compilePatterns(t.Databases.Exclude); err != nil {
			return fmt.Errorf("validation: targets[%d].databases.exclude: %w", i, err)
		}
	}

	return nil
}

// DatabaseFilters compiles databases.include/exclude. A target that sets no
// exclude list keeps the default one (templates and managed-service admin
// databases); one that sets it replaces the default, as documented. The
// patterns were validated by LoadConfig, so an error here means the config
// was built by hand and skipped validation.
func (t TargetConfig) DatabaseFilters() (include, exclude []*regexp.Regexp, err error) {
	include, err = compilePatterns(t.Databases.Include)
	if err != nil {
		return nil, nil, fmt.Errorf("databases.include: %w", err)
	}
	if len(t.Databases.Exclude) == 0 {
		return include, DefaultDatabaseExcludes(), nil
	}
	exclude, err = compilePatterns(t.Databases.Exclude)
	if err != nil {
		return nil, nil, fmt.Errorf("databases.exclude: %w", err)
	}
	return include, exclude, nil
}

func compilePatterns(patterns []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("invalid pattern %q: %w", p, err)
		}
		out = append(out, re)
	}
	return out, nil
}

// maxPushInterval is the server's InstanceStaleAfter: a target that pushes
// less often than this is counted as down between two healthy pushes.
const maxPushInterval = 90 * time.Second

// GetParsedPushInterval returns the parsed push interval duration.
func (c *Config) GetParsedPushInterval() time.Duration {
	return c.parsedPushInterval
}

// GetParsedBufferMaxSize returns the validated buffer size limit.
func (c *Config) GetParsedBufferMaxSize() int64 { return c.parsedBufferMaxSize }

// GetParsedBufferMaxAge returns the validated buffer age limit.
func (c *Config) GetParsedBufferMaxAge() time.Duration { return c.parsedBufferMaxAge }

// GetCheckInterval returns a validated per-check interval, or zero when the
// check uses its implementation default.
func (c *Config) GetCheckInterval(name string) time.Duration {
	return c.parsedCheckIntervals[name]
}

func parseByteSize(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	units := []struct {
		suffix string
		factor int64
	}{
		{"GIB", 1 << 30}, {"MIB", 1 << 20}, {"KIB", 1 << 10},
		{"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1},
	}
	upper := strings.ToUpper(s)
	factor := int64(1)
	number := upper
	for _, unit := range units {
		if strings.HasSuffix(upper, unit.suffix) {
			factor = unit.factor
			number = strings.TrimSpace(upper[:len(upper)-len(unit.suffix)])
			break
		}
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || n <= 0 {
		if err == nil {
			err = fmt.Errorf("must be greater than zero")
		}
		return 0, fmt.Errorf("invalid size %q: %w", raw, err)
	}
	maxInt64 := int64(^uint64(0) >> 1)
	if n > maxInt64/factor {
		return 0, fmt.Errorf("size %q overflows int64", raw)
	}
	return n * factor, nil
}

// GetToken returns the server token.
func (c *Config) GetToken() string {
	return c.Server.Token
}

// String returns a string representation of the config without exposing the DSN or token.
// This is safe for logging.
func (c *Config) String() string {
	var sb strings.Builder
	sb.WriteString("Config{")
	fmt.Fprintf(&sb, "Server.URL=%q ", c.Server.URL)
	fmt.Fprintf(&sb, "IdentityPath=%q ", c.IdentityPath)
	sb.WriteString("Targets=[")
	for i, t := range c.Targets {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "(name=%q)", t.Name)
	}
	sb.WriteString("]}")
	return sb.String()
}
