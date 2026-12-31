package advisor

import (
	"slices"
	"sort"

	"github.com/manprint/pglens/internal/pgtype"
)

// DefaultValueLabel is the label of a setting fact that carries the built-in
// default (pg_settings.boot_val). The agent sends it with every setting it
// reports only because its value is not that default.
const DefaultValueLabel = "boot_val"

// DriftExcludedSettings are settings expected to differ between members of
// one cluster: where an instance lives, and how a standby follows and recovers.
// The settings-drift API and the config.drift rule share the list: the rule
// used to exclude only three of them and reported, as drift, differences the
// drift view deliberately hides.
var DriftExcludedSettings = []string{
	"archive_cleanup_command", "cluster_name", "config_file", "data_directory",
	"external_pid_file", "hba_file", "hot_standby", "ident_file",
	"listen_addresses", "port", "primary_conninfo", "primary_slot_name",
	"promote_trigger_file", "recovery_end_command", "recovery_min_apply_delay",
	"recovery_target", "recovery_target_action", "recovery_target_inclusive",
	"recovery_target_lsn", "recovery_target_name", "recovery_target_time",
	"recovery_target_timeline", "recovery_target_xid", "restore_command",
	"synchronous_standby_names",
}

// SettingDriftExcluded reports whether a difference in a setting between
// cluster members is expected rather than drift. Internal settings are fixed
// at build or initdb time or report server state (in_hot_standby).
func SettingDriftExcluded(name, context string) bool {
	return context == "internal" || slices.Contains(DriftExcludedSettings, name)
}

// SettingValue is one setting as a member reported it. Default is its built-in
// default, nil when the agent did not say.
type SettingValue struct {
	Value   string
	Context string
	Default *string
}

// SettingsMember is one cluster member with the settings of its latest scrape.
type SettingsMember struct {
	Version  pgtype.PGVersion
	Tier     pgtype.PermTier
	Settings map[string]SettingValue
}

// DriftedSetting is a setting whose value is not the same on every member that
// is known to have one. Values is keyed by the index of the member.
type DriftedSetting struct {
	Name   string
	Values map[int]string
}

// SettingDrift compares the members of one cluster, in setting name order. An
// agent leaves out the settings at their default, so a member that does not
// report a setting another member changed runs with the default: that is the
// most common drift, and the comparison of reported values alone missed it.
func SettingDrift(members []SettingsMember) []DriftedSetting {
	names := map[string]bool{}
	saysDefaults := make([]bool, len(members))
	for i, m := range members {
		for name, v := range m.Settings {
			names[name] = names[name] || SettingDriftExcluded(name, v.Context)
			saysDefaults[i] = saysDefaults[i] || v.Default != nil
		}
	}
	var out []DriftedSetting
	for name, excluded := range names {
		if excluded {
			continue
		}
		values := map[int]string{}
		distinct := map[string]bool{}
		for i := range members {
			value, ok := settingOf(members, i, name, saysDefaults[i])
			if ok {
				values[i], distinct[value] = value, true
			}
		}
		if len(distinct) > 1 {
			out = append(out, DriftedSetting{Name: name, Values: values})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// settingOf is the value of a setting on members[i]. One it does not report is
// at the default another member names, provided its own agent leaves out only
// defaults (saysDefaults), runs the same major version, and may read every
// setting that member's agent reads: PostgreSQL hides some from a plain role.
func settingOf(members []SettingsMember, i int, name string, saysDefaults bool) (string, bool) {
	m := members[i]
	if v, ok := m.Settings[name]; ok {
		return v.Value, true
	}
	if !saysDefaults {
		return "", false
	}
	for j, other := range members {
		v, ok := other.Settings[name]
		if j == i || !ok || v.Default == nil {
			continue
		}
		if other.Version.Major() == m.Version.Major() && m.Tier >= other.Tier {
			return *v.Default, true
		}
	}
	return "", false
}

// settingsMembers are this instance, first, and its siblings.
func settingsMembers(s *Snapshot) []SettingsMember {
	member := func(version pgtype.PGVersion, tier pgtype.PermTier, settings, contexts, defaults map[string]string) SettingsMember {
		m := SettingsMember{Version: version, Tier: tier, Settings: make(map[string]SettingValue, len(settings))}
		for name, value := range settings {
			v := SettingValue{Value: value, Context: contexts[name]}
			if d, ok := defaults[name]; ok {
				v.Default = &d
			}
			m.Settings[name] = v
		}
		return m
	}
	out := []SettingsMember{member(s.PGVersion, s.PermTier, s.Settings, s.SettingContexts, s.SettingDefaults)}
	for _, sib := range s.Siblings {
		out = append(out, member(sib.PGVersion, sib.PermTier, sib.Settings, sib.SettingContexts, sib.SettingDefaults))
	}
	return out
}
