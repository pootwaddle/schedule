package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/go-co-op/gocron/v2"
	"github.com/pootwaddle/slogger"
)

// defaultConfig is where schedule.yaml lives on SKELTON, next to the .bats.
const defaultConfig = `C:\AUTOJOB\schedule.yaml`

func DateEqual(date1, date2 time.Time) bool {
	y1, m1, d1 := date1.Date()
	y2, m2, d2 := date2.Date()
	return y1 == y2 && m1 == m2 && d1 == d2
}

// You can reload logger on log rotation if needed, or just rely on its internal logic.
func rotateLogging(last time.Time) time.Time {
	if !DateEqual(last, time.Now()) {
		slogger.ReloadLogger()
		slogger.With("date", time.Now().Format("2006-01-02")).Info("Log rotated for new day")
		return time.Now()
	}
	return last
}

func main() {
	configPath := flag.String("config", defaultConfig, "path to schedule.yaml")
	check := flag.Bool("check", false, "validate schedule.yaml, list every job's next run, and exit")
	flag.Parse()

	if *check {
		os.Exit(runCheck(*configPath))
	}

	defer slogger.CloseLogger()
	slogger.ReloadLogger() // Ensures env config is loaded at start
	slogger.Info("👋 Starting scheduler")

	// No schedule is safer than a wrong one: a bad file at startup stops here.
	cfg, err := loadConfig(*configPath)
	if err != nil {
		slogger.Errorf("Can't start: %v", err)
		os.Exit(1)
	}
	fi, err := os.Stat(*configPath)
	if err != nil {
		slogger.Errorf("Can't start: %v", err)
		os.Exit(1)
	}

	s, err := gocron.NewScheduler(gocron.WithLocation(time.Local))
	if err != nil {
		slogger.Errorf("Can't start scheduler: %v", err)
		os.Exit(1)
	}

	js := &jobSet{s: s, path: *configPath, modTime: fi.ModTime(), cfg: cfg}
	if err := js.addAll(); err != nil {
		slogger.Errorf("Can't schedule jobs: %v", err)
		os.Exit(1)
	}

	// Internal jobs, not in schedule.yaml.
	lastRotation := time.Now()
	rotateLog := func() {
		slogger.With("job", "RotateLog 🔄").Info("Running job")
		lastRotation = rotateLogging(lastRotation)
	}
	// Heartbeat also picks up edits to schedule.yaml, so a change applies
	// within one heartbeat with no restart.
	heartbeat := func() {
		slogger.With("job", "Heartbeat 💓").Info("Running Job")
		js.reloadIfChanged()
	}
	if _, err := s.NewJob(gocron.DailyJob(1, gocron.NewAtTimes(gocron.NewAtTime(0, 2, 1))),
		gocron.NewTask(rotateLog), gocron.WithName("RotateLog 🔄"),
		gocron.WithSingletonMode(gocron.LimitModeReschedule)); err != nil {
		slogger.Errorf("Can't schedule RotateLog: %v", err)
		os.Exit(1)
	}
	if _, err := s.NewJob(gocron.DurationJob(cfg.heartbeatEvery),
		gocron.NewTask(heartbeat), gocron.WithName("Heartbeat 💓"),
		gocron.WithSingletonMode(gocron.LimitModeReschedule),
		gocron.WithStartAt(gocron.WithStartImmediately())); err != nil {
		slogger.Errorf("Can't schedule Heartbeat: %v", err)
		os.Exit(1)
	}

	s.Start()
	slogger.Infof("✅ %d jobs scheduled from %s (heartbeat %s), waiting for execution...",
		len(js.ids), *configPath, cfg.heartbeatEvery)

	// Block forever in idiomatic Go style
	select {}
}

// runCheck validates the yaml and prints each job's next run, so an edit can
// be checked before (or right after) it's saved on SKELTON. The jobs get no-op
// tasks, so nothing runs.
func runCheck(path string) int {
	cfg, err := loadConfig(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		return 1
	}
	s, err := gocron.NewScheduler(gocron.WithLocation(time.Local))
	if err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		return 1
	}
	defer s.Shutdown()

	type row struct {
		name, bat string
		next      time.Time
	}
	var rows []row
	type added struct {
		job gocron.Job
		bat string
	}
	var jobs []added
	for _, j := range cfg.Jobs {
		if j.Disabled {
			continue
		}
		def, _ := j.definition()
		job, err := s.NewJob(def, gocron.NewTask(func() {}), gocron.WithName(j.Name))
		if err != nil {
			fmt.Fprintf(os.Stderr, "❌ %s: %v\n", j.Name, err)
			return 1
		}
		jobs = append(jobs, added{job, cfg.batPath(j)})
	}
	s.Start()
	time.Sleep(200 * time.Millisecond) // let the scheduler place the jobs
	for _, a := range jobs {
		next, _ := a.job.NextRun()
		rows = append(rows, row{a.job.Name(), a.bat, next})
	}
	sort.Slice(rows, func(a, b int) bool { return rows[a].next.Before(rows[b].next) })

	fmt.Printf("✅ %s is valid: %d jobs, heartbeat %s\n\n", path, len(rows), cfg.heartbeatEvery)
	for _, r := range rows {
		fmt.Printf("  %s  %-22s %s\n", r.next.Format("Mon 2006-01-02 15:04:05"), r.name, r.bat)
	}
	var off []string
	for _, j := range cfg.Jobs {
		if j.Disabled {
			off = append(off, j.Name)
		}
	}
	if len(off) > 0 {
		fmt.Printf("\n  disabled: %v\n", off)
	}
	return 0
}
