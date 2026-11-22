package main

import (
	"fmt"
	"os"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/go-co-op/gocron/v2"
	"github.com/google/uuid"
	"github.com/pootwaddle/slogger"
)

// jobSet tracks the yaml jobs currently in the scheduler, so a reload can
// change only what changed in schedule.yaml.
type jobSet struct {
	mu      sync.Mutex
	s       gocron.Scheduler
	path    string
	modTime time.Time
	cfg     *Config
	ids     map[string]uuid.UUID // job name -> gocron job ID
}

// jobDiff is what a reload has to do, by job name.
type jobDiff struct {
	Add, Remove, Change []string
}

func (d jobDiff) empty() bool { return len(d.Add)+len(d.Remove)+len(d.Change) == 0 }

// diffJobs compares the enabled jobs before and after an edit. A disabled job
// isn't in either map, so disabling one removes it and enabling adds it. The
// check block is jobcheck's, so a change there alone isn't a job change.
func diffJobs(old, new map[string]JobConfig) jobDiff {
	var d jobDiff
	for name, nj := range new {
		oj, ok := old[name]
		switch {
		case !ok:
			d.Add = append(d.Add, name)
		case !sameSchedule(oj, nj):
			d.Change = append(d.Change, name)
		}
	}
	for name := range old {
		if _, ok := new[name]; !ok {
			d.Remove = append(d.Remove, name)
		}
	}
	sort.Strings(d.Add)
	sort.Strings(d.Remove)
	sort.Strings(d.Change)
	return d
}

func sameSchedule(a, b JobConfig) bool {
	a.Check, b.Check = nil, nil
	return reflect.DeepEqual(a, b)
}

// jobOptions are shared by every yaml job: its name for gocron's logs, and
// no overlapping runs (a run that's due while the last one is still going is
// skipped, as with the old scheduler). Interval jobs also run right away at
// startup, as they did before, but not when a reload adds them.
func jobOptions(j JobConfig, atStartup bool) []gocron.JobOption {
	opts := []gocron.JobOption{
		gocron.WithName(j.Name),
		gocron.WithSingletonMode(gocron.LimitModeReschedule),
	}
	if atStartup && j.Every != "" {
		opts = append(opts, gocron.WithStartAt(gocron.WithStartImmediately()))
	}
	return opts
}

func (js *jobSet) task(j JobConfig) gocron.Task {
	path, name, logOutput := js.cfg.batPath(j), j.Name, j.LogOutput
	return gocron.NewTask(func() { runBat(name, path, logOutput) })
}

// addAll schedules every enabled job at startup.
func (js *jobSet) addAll() error {
	js.ids = map[string]uuid.UUID{}
	for name, j := range js.cfg.enabled() {
		def, err := j.definition()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		job, err := js.s.NewJob(def, js.task(j), jobOptions(j, true)...)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		js.ids[name] = job.ID()
	}
	return nil
}

// reloadIfChanged runs from Heartbeat. It reloads schedule.yaml when its
// modification time has moved. A file that doesn't load or validate is
// logged once (per save) and the running schedule is kept.
func (js *jobSet) reloadIfChanged() {
	js.mu.Lock()
	defer js.mu.Unlock()

	fi, err := os.Stat(js.path)
	if err != nil {
		slogger.Errorf("schedule.yaml reload: %v; keeping the running schedule", err)
		return
	}
	if fi.ModTime().Equal(js.modTime) {
		return
	}
	js.modTime = fi.ModTime()

	cfg, err := loadConfig(js.path)
	if err != nil {
		slogger.Errorf("schedule.yaml changed but has errors; keeping the running schedule: %v", err)
		return
	}
	if cfg.heartbeatEvery != js.cfg.heartbeatEvery {
		slogger.Warnf("schedule.yaml: heartbeat is read at startup only; %s takes effect after a restart", cfg.Heartbeat)
	}

	oldJobs, newJobs := js.cfg.enabled(), cfg.enabled()
	d := diffJobs(oldJobs, newJobs)
	js.cfg = cfg // task() below resolves bats against the new config
	if d.empty() {
		slogger.Info("schedule.yaml saved with no job changes")
		return
	}

	failed := 0
	for _, name := range d.Remove {
		if err := js.s.RemoveJob(js.ids[name]); err != nil {
			slogger.With("job", name, "error", err).Error("Reload: remove failed")
			failed++
			continue
		}
		delete(js.ids, name)
		slogger.With("job", name).Info("Reload: removed")
	}
	for _, name := range d.Add {
		j := newJobs[name]
		def, _ := j.definition()
		job, err := js.s.NewJob(def, js.task(j), jobOptions(j, false)...)
		if err != nil {
			slogger.With("job", name, "error", err).Error("Reload: add failed")
			failed++
			continue
		}
		js.ids[name] = job.ID()
		slogger.With("job", name, "next", nextRun(job)).Info("Reload: added")
	}
	for _, name := range d.Change {
		j := newJobs[name]
		def, _ := j.definition()
		job, err := js.s.Update(js.ids[name], def, js.task(j), jobOptions(j, false)...)
		if err != nil {
			slogger.With("job", name, "error", err).Error("Reload: update failed")
			failed++
			continue
		}
		js.ids[name] = job.ID()
		slogger.With("job", name, "next", nextRun(job)).Info("Reload: changed")
	}
	slogger.Infof("Reloaded schedule.yaml: +%d -%d ~%d (%d failed)", len(d.Add), len(d.Remove), len(d.Change), failed)
}

// nextRun formats a job's next run for the log; gocron fills it in once the
// scheduler has placed the job, which can lag an add by a moment.
func nextRun(j gocron.Job) string {
	t, err := j.NextRun()
	if err != nil || t.IsZero() {
		return "pending"
	}
	return t.Format("2006-01-02 15:04:05")
}
