package advisor

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/internal/pgtype"
)

func text(s string) *string { return &s }

// A member at the default does not report the setting: the default the other
// member sends with its own value tells what it runs with.
func TestSettingDrift_MemberAtTheDefault(t *testing.T) {
	changed := SettingsMember{Version: 180003, Tier: pgtype.TierReadOnly, Settings: map[string]SettingValue{
		"log_lock_waits": {Value: "on", Default: text("off")},
		"TimeZone":       {Value: "UTC", Default: text("GMT")},
	}}
	atDefault := SettingsMember{Version: 180001, Tier: pgtype.TierReadOnly, Settings: map[string]SettingValue{"TimeZone": {Value: "UTC", Default: text("GMT")}}}
	require.Equal(t, []DriftedSetting{{Name: "log_lock_waits", Values: map[int]string{0: "on", 1: "off", 2: "on"}}},
		SettingDrift([]SettingsMember{changed, atDefault, changed}))

	for name, member := range map[string]SettingsMember{
		"an agent that does not send defaults may have left it out for another reason": {Version: 180003, Settings: map[string]SettingValue{"TimeZone": {Value: "UTC"}}},
		"another major version may have another default":                               {Version: 170003, Settings: atDefault.Settings},
	} {
		require.Empty(t, SettingDrift([]SettingsMember{changed, member}), name)
	}
	privileged := changed
	privileged.Tier = pgtype.TierSignal
	require.Empty(t, SettingDrift([]SettingsMember{privileged, atDefault}), "a plain role is not shown every setting")
}

func TestSettingDrift_ReportedValuesAndExclusions(t *testing.T) {
	a := SettingsMember{Settings: map[string]SettingValue{"work_mem": {Value: "4096"}, "fsync": {Value: "on"}, "port": {Value: "5432"}, "restore_command": {Value: "cp [redacted]"}, "in_hot_standby": {Value: "off", Context: "internal"}, "autovacuum": {Value: "on"}}}
	b := SettingsMember{Settings: map[string]SettingValue{"work_mem": {Value: "8192"}, "fsync": {Value: "on"}, "port": {Value: "5433"}, "restore_command": {Value: ""}, "in_hot_standby": {Value: "on", Context: "internal"}, "autovacuum": {Value: "off"}}}
	require.Equal(t, []DriftedSetting{
		{Name: "autovacuum", Values: map[int]string{0: "on", 1: "off"}},
		{Name: "work_mem", Values: map[int]string{0: "4096", 1: "8192"}},
	}, SettingDrift([]SettingsMember{a, b}))
	require.Empty(t, SettingDrift([]SettingsMember{a}))
	require.Empty(t, SettingDrift(nil))
}

// config.drift is raised on the member that runs with the default too.
func TestPackC_DriftNamesAMemberAtTheDefault(t *testing.T) {
	sibling := uuid.New()
	s := &Snapshot{
		PGVersion: 180003, Settings: map[string]string{"TimeZone": "UTC"}, SettingDefaults: map[string]string{"TimeZone": "GMT"},
		Siblings: []SiblingInfo{{
			InstanceID: sibling, PGVersion: 180003,
			Settings:        map[string]string{"TimeZone": "UTC", "log_lock_waits": "on"},
			SettingDefaults: map[string]string{"TimeZone": "GMT", "log_lock_waits": "off"},
		}},
	}
	f := ruleByID(t, "config.drift").Evaluate(s)
	require.Len(t, f, 1)
	require.Equal(t, "setting:log_lock_waits", f[0].ObjectName)
	require.Equal(t, `setting log_lock_waits is "off" here and "on" on `+sibling.String(), f[0].Detail)
}
