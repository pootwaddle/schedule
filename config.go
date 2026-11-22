package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-co-op/gocron/v2"
	"go.yaml.in/yaml/v4"
)

// Config is schedule.yaml.
type Config struct {
	// Heartbeat is how often the liveness line is logged and schedule.yaml is
	// checked for changes, e.g. "30m". Read at startup only.
	Heartbeat string      `yaml:"heartbeat"`
	Jobs      []JobConfig `yaml:"jobs"`

	dir            string        // folder holding schedule.yaml; bats resolve against it
	heartbeatEvery time.Duration // parsed Heartbeat
}

// JobConfig is one job. Exactly one of Daily, Weekly, Monthly, Every or Cron
// must be set.
type JobConfig struct {
	Name      string   `yaml:"name"`
	Bat       string   `yaml:"bat"`
	Daily     []string `yaml:"daily"`   // "HH:MM:SS" times
	Weekly    *DaysAt  `yaml:"weekly"`  // days: weekday names
	Monthly   *DaysAt  `yaml:"monthly"` // days: 1-31, or -1 for the last day
	Every     string   `yaml:"every"`   // Go duration, e.g. "2m"; runs at startup too
	Cron      string   `yaml:"cron"`    // six fields, seconds first
	Disabled  bool     `yaml:"disabled"`
	LogOutput bool     `yaml:"log_output"` // on failure, log the .bat's output
	Check     *Check   `yaml:"check"`      // what jobcheck looks for; schedule.exe only validates it
}

// Check tells jobcheck (github.com/pootwaddle/jobcheck) how to tell that a job
// ran: zips in D:\ARCHIVE and/or slogger.Done records. jobcheck works out how
// many runs to expect from the job's schedule. schedule.exe ignores it apart
// from validating it, and changing it doesn't reschedule the job.
type Check struct {
	Zip        string `yaml:"zip"`          // glob in D:\ARCHIVE, e.g. "webbystats_*.zip"
	Mai        bool   `yaml:"mai"`          // a zip must hold a .MAI (the tool wrote its email)
	Done       string `yaml:"done"`         // slogger.Done program name (the exe, lowercased)
	DonePerRun int    `yaml:"done_per_run"` // done records per run, default 1
	Min        int    `yaml:"min"`          // expected runs, overriding the schedule's count
}

func (c *Check) validate() error {
	var errs []error
	if c.Zip == "" && c.Done == "" {
		errs = append(errs, errors.New("check: want zip, done or both"))
	}
	if c.Zip != "" {
		if strings.ContainsAny(c.Zip, `/\`) {
			errs = append(errs, fmt.Errorf("check: zip %q: a file name pattern, not a path", c.Zip))
		} else if _, err := filepath.Match(c.Zip, ""); err != nil {
			errs = append(errs, fmt.Errorf("check: zip %q: %w", c.Zip, err))
		}
	}
	if c.Mai && c.Zip == "" {
		errs = append(errs, errors.New("check: mai needs zip"))
	}
	if c.DonePerRun < 0 || (c.DonePerRun > 0 && c.Done == "") {
		errs = append(errs, errors.New("check: done_per_run needs done, and at least 1"))
	}
	if c.Min < 0 {
		errs = append(errs, errors.New("check: min can't be negative"))
	}
	return errors.Join(errs...)
}

// DaysAt is the weekly/monthly form: which days, and at what times.
type DaysAt struct {
	Days []string `yaml:"days"`
	At   []string `yaml:"at"`
}

const defaultHeartbeat = 30 * time.Minute

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg, err := decodeConfig(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	cfg.dir = filepath.Dir(abs)
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// decodeConfig parses the YAML. A misspelled key is an error, not a silently
// ignored setting (same as retention and backup).
func decodeConfig(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Load(data, &cfg, yaml.WithKnownFields()); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// validate checks every job, including the disabled ones, so a mistake is
// caught when it's made, not when the job is switched back on.
func (c *Config) validate() error {
	c.heartbeatEvery = defaultHeartbeat
	if c.Heartbeat != "" {
		d, err := time.ParseDuration(c.Heartbeat)
		if err != nil || d < time.Minute {
			return fmt.Errorf("heartbeat %q: want a duration of at least 1m, e.g. 30m", c.Heartbeat)
		}
		c.heartbeatEvery = d
	}
	if len(c.Jobs) == 0 {
		return errors.New("no jobs")
	}

	var errs []error
	seen := map[string]bool{}
	for i := range c.Jobs {
		j := &c.Jobs[i]
		label := j.Name
		if label == "" {
			label = fmt.Sprintf("job #%d", i+1)
		}
		if j.Name == "" {
			errs = append(errs, fmt.Errorf("%s: missing name", label))
		} else if seen[j.Name] {
			errs = append(errs, fmt.Errorf("%s: duplicate name", label))
		}
		seen[j.Name] = true

		if j.Bat == "" {
			errs = append(errs, fmt.Errorf("%s: missing bat", label))
		} else if _, err := os.Stat(c.batPath(*j)); err != nil {
			errs = append(errs, fmt.Errorf("%s: bat %s not found", label, c.batPath(*j)))
		}
		if _, err := j.definition(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label, err))
		}
		if j.Check != nil {
			if err := j.Check.validate(); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", label, err))
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	// gocron checks what the parsing above can't (a cron spec, mostly) when a
	// job is added, so add them all to a scheduler that never starts.
	return tryDefinitions(c.Jobs)
}

// batPath resolves a job's .bat against the yaml's folder (C:\AUTOJOB).
func (c *Config) batPath(j JobConfig) string {
	if filepath.IsAbs(j.Bat) {
		return j.Bat
	}
	return filepath.Join(c.dir, j.Bat)
}

// enabled returns the jobs that should be scheduled, by name.
func (c *Config) enabled() map[string]JobConfig {
	out := map[string]JobConfig{}
	for _, j := range c.Jobs {
		if !j.Disabled {
			out[j.Name] = j
		}
	}
	return out
}

// definition turns the job's one schedule key into a gocron JobDefinition.
func (j JobConfig) definition() (gocron.JobDefinition, error) {
	set := 0
	for _, b := range []bool{len(j.Daily) > 0, j.Weekly != nil, j.Monthly != nil, j.Every != "", j.Cron != ""} {
		if b {
			set++
		}
	}
	if set != 1 {
		return nil, fmt.Errorf("want exactly one of daily, weekly, monthly, every, cron (found %d)", set)
	}

	switch {
	case len(j.Daily) > 0:
		at, err := parseAtTimes(j.Daily)
		if err != nil {
			return nil, fmt.Errorf("daily: %w", err)
		}
		return gocron.DailyJob(1, at), nil

	case j.Weekly != nil:
		if len(j.Weekly.Days) == 0 {
			return nil, errors.New("weekly: no days")
		}
		var days []time.Weekday
		for _, d := range j.Weekly.Days {
			wd, ok := weekdays[strings.ToLower(d)]
			if !ok {
				return nil, fmt.Errorf("weekly: unknown day %q", d)
			}
			days = append(days, wd)
		}
		at, err := parseAtTimes(j.Weekly.At)
		if err != nil {
			return nil, fmt.Errorf("weekly: %w", err)
		}
		return gocron.WeeklyJob(1, gocron.NewWeekdays(days[0], days[1:]...), at), nil

	case j.Monthly != nil:
		if len(j.Monthly.Days) == 0 {
			return nil, errors.New("monthly: no days")
		}
		var days []int
		for _, d := range j.Monthly.Days {
			n, err := strconv.Atoi(d)
			if err != nil || n == 0 || n < -28 || n > 31 {
				return nil, fmt.Errorf("monthly: day %q: want 1-31, or -1 for the last day", d)
			}
			days = append(days, n)
		}
		at, err := parseAtTimes(j.Monthly.At)
		if err != nil {
			return nil, fmt.Errorf("monthly: %w", err)
		}
		return gocron.MonthlyJob(1, gocron.NewDaysOfTheMonth(days[0], days[1:]...), at), nil

	case j.Every != "":
		d, err := time.ParseDuration(j.Every)
		if err != nil || d < time.Minute {
			return nil, fmt.Errorf("every %q: want a duration of at least 1m, e.g. 5m", j.Every)
		}
		return gocron.DurationJob(d), nil

	default:
		if len(strings.Fields(j.Cron)) != 6 {
			return nil, fmt.Errorf("cron %q: want six fields, seconds first", j.Cron)
		}
		return gocron.CronJob(j.Cron, true), nil
	}
}

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday,
	"wednesday": time.Wednesday, "thursday": time.Thursday, "friday": time.Friday,
	"saturday": time.Saturday,
}

// parseAtTimes reads "HH:MM:SS" (or "HH:MM") times.
func parseAtTimes(times []string) (gocron.AtTimes, error) {
	if len(times) == 0 {
		return nil, errors.New("no times")
	}
	var ats []gocron.AtTime
	for _, s := range times {
		t, err := time.Parse("15:04:05", s)
		if err != nil {
			t, err = time.Parse("15:04", s)
		}
		if err != nil {
			return nil, fmt.Errorf("time %q: want HH:MM:SS", s)
		}
		ats = append(ats, gocron.NewAtTime(uint(t.Hour()), uint(t.Minute()), uint(t.Second())))
	}
	return gocron.NewAtTimes(ats[0], ats[1:]...), nil
}

// tryDefinitions adds every job, with a no-op task, to a scheduler that is
// never started, so gocron reports anything it would reject at runtime.
func tryDefinitions(jobs []JobConfig) error {
	s, err := gocron.NewScheduler(gocron.WithLocation(time.Local))
	if err != nil {
		return err
	}
	defer s.Shutdown()
	var errs []error
	for _, j := range jobs {
		def, _ := j.definition()
		if _, err := s.NewJob(def, gocron.NewTask(func() {})); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", j.Name, err))
		}
	}
	return errors.Join(errs...)
}
