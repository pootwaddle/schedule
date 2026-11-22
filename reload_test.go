package main

import (
	"reflect"
	"testing"
)

func TestDiffJobs(t *testing.T) {
	old := map[string]JobConfig{
		"Same":    {Name: "Same", Bat: "a.bat", Every: "5m"},
		"Moved":   {Name: "Moved", Bat: "b.bat", Daily: []string{"03:00:00"}},
		"Dropped": {Name: "Dropped", Bat: "c.bat", Every: "2m"},
		"NewBat":  {Name: "NewBat", Bat: "d.bat", Every: "2m"},
	}
	new := map[string]JobConfig{
		"Same":   {Name: "Same", Bat: "a.bat", Every: "5m"},
		"Moved":  {Name: "Moved", Bat: "b.bat", Daily: []string{"03:30:00"}},
		"NewBat": {Name: "NewBat", Bat: "e.bat", Every: "2m"},
		"Added":  {Name: "Added", Bat: "f.bat", Monthly: &DaysAt{Days: []string{"1"}, At: []string{"04:10:00"}}},
	}
	got := diffJobs(old, new)
	want := jobDiff{
		Add:    []string{"Added"},
		Remove: []string{"Dropped"},
		Change: []string{"Moved", "NewBat"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diffJobs = %+v, want %+v", got, want)
	}
	if !diffJobs(old, old).empty() {
		t.Error("diffJobs(old, old) not empty")
	}

	// A check block is jobcheck's: editing it doesn't reschedule the job.
	withCheck := map[string]JobConfig{}
	for k, v := range old {
		v.Check = &Check{Zip: k + "_*.zip"}
		withCheck[k] = v
	}
	if d := diffJobs(old, withCheck); !d.empty() {
		t.Errorf("check-only edit = %+v, want no change", d)
	}
}

// Disabled jobs never reach diffJobs: enabled() leaves them out, so disabling
// a job is a removal and re-enabling it an add.
func TestEnabledDropsDisabled(t *testing.T) {
	cfg := &Config{Jobs: []JobConfig{
		{Name: "On", Every: "5m"},
		{Name: "Off", Every: "5m", Disabled: true},
	}}
	en := cfg.enabled()
	if _, ok := en["Off"]; ok || len(en) != 1 {
		t.Errorf("enabled = %v", en)
	}
}
