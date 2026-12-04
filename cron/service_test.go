/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package cron

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestSaveStore_FilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file permission bits are not enforced on Windows")
	}

	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")

	cs := NewCronService(storePath, nil)

	_, err := cs.AddJob("test", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "hello", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}

	info, err := os.Stat(storePath)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}

	perm := info.Mode().Perm()
	if perm != 0o600 {
		t.Errorf("cron store has permission %04o, want 0600", perm)
	}
}

func TestListJobs_IncludeDisabled_ReturnsCopy(t *testing.T) {
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")
	cs := NewCronService(storePath, nil)

	_, err := cs.AddJob("job-one", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg1", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}
	_, err = cs.AddJob("job-two", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg2", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}

	jobs := cs.ListJobs(true)
	if len(jobs) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(jobs))
	}

	originalName := jobs[0].Name
	jobs[0].Name = "mutated-name"

	jobs2 := cs.ListJobs(true)
	if jobs2[0].Name != originalName {
		t.Errorf("ListJobs returned a reference to internal data: mutation was visible on second call (got %q, want %q)", jobs2[0].Name, originalName)
	}
}

func TestListJobs_ConcurrentModification(t *testing.T) {
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")
	cs := NewCronService(storePath, nil)

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for range 10 {
			if _, err := cs.AddJob("job", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg", "agent", "cli", "direct", "channel", "", ""); err != nil {
				t.Errorf("AddJob: %v", err)
			}
		}
	}()

	go func() {
		defer wg.Done()
		for range 10 {
			_ = cs.ListJobs(true)
		}
	}()

	wg.Wait()
}

func TestRemoveJob_SaveFailure_ReturnsError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file permission bits are not enforced on Windows")
	}

	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")
	cs := NewCronService(storePath, nil)

	job, err := cs.AddJob("test-job", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}

	storeDir := filepath.Dir(storePath)
	if err := os.Chmod(storeDir, 0o444); err != nil {
		t.Fatalf("chmod failed: %v", err)
	}
	defer func() {
		if err := os.Chmod(storeDir, 0o755); err != nil {
			t.Errorf("restore chmod: %v", err)
		}
	}()

	_, removeErr := cs.RemoveJob(job.ID)
	if removeErr == nil {
		t.Error("expected RemoveJob to return an error when the store directory is not writable, got nil")
	}
}

func TestEnableJob_SaveFailure_ReturnsError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file permission bits are not enforced on Windows")
	}

	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")
	cs := NewCronService(storePath, nil)

	job, err := cs.AddJob("test-job", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}

	storeDir := filepath.Dir(storePath)
	if err := os.Chmod(storeDir, 0o444); err != nil {
		t.Fatalf("chmod failed: %v", err)
	}
	defer func() {
		if err := os.Chmod(storeDir, 0o755); err != nil {
			t.Errorf("restore chmod: %v", err)
		}
	}()

	_, enableErr := cs.EnableJob(job.ID, false)
	if enableErr == nil {
		t.Error("expected EnableJob to return an error when the store directory is not writable, got nil")
	}
}

func TestCheckJobs_LoadStoreFailure_PreservesJobs(t *testing.T) {
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")
	cs := NewCronService(storePath, nil)

	_, err := cs.AddJob("job-one", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg1", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}
	_, err = cs.AddJob("job-two", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg2", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}

	// Corrupt the store file with invalid JSON.
	if err := os.WriteFile(storePath, []byte("not valid json"), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// Reset fileModTime so the mtime check in checkJobs triggers a reload attempt.
	cs.fileModTime = time.Time{}

	// checkJobs is accessible because tests are in package cron (same package).
	// Mark the service as running so checkJobs does not bail out early.
	cs.running = true
	cs.checkJobs()
	cs.running = false

	jobs := cs.ListJobs(true)
	if len(jobs) != 2 {
		t.Errorf("expected 2 jobs after failed reload, got %d (jobs should be preserved on unmarshal error)", len(jobs))
	}
}

// ----------------------------------------------------------------------------
// computeNextRun
// ----------------------------------------------------------------------------

func TestComputeNextRun_At_Future(t *testing.T) {
	cs := newTestService(t)
	future := time.Now().Add(1 * time.Hour).UnixMilli()
	schedule := &CronSchedule{Kind: "at", AtMS: &future}

	result := cs.computeNextRun(schedule, time.Now().UnixMilli())

	if result == nil {
		t.Fatal("expected non-nil result for future 'at' schedule")
	}
	if *result != future {
		t.Errorf("expected %d, got %d", future, *result)
	}
}

func TestComputeNextRun_At_Past(t *testing.T) {
	cs := newTestService(t)
	past := time.Now().Add(-1 * time.Hour).UnixMilli()
	schedule := &CronSchedule{Kind: "at", AtMS: &past}

	result := cs.computeNextRun(schedule, time.Now().UnixMilli())

	if result != nil {
		t.Errorf("expected nil for past 'at' schedule, got %d", *result)
	}
}

func TestComputeNextRun_Every(t *testing.T) {
	cs := newTestService(t)
	everyMS := int64(60_000)
	schedule := &CronSchedule{Kind: "every", EveryMS: &everyMS}
	nowMS := time.Now().UnixMilli()

	result := cs.computeNextRun(schedule, nowMS)

	if result == nil {
		t.Fatal("expected non-nil result for 'every' schedule")
	}
	expected := nowMS + everyMS
	if *result != expected {
		t.Errorf("expected %d, got %d", expected, *result)
	}
}

func TestComputeNextRun_Every_ZeroInterval(t *testing.T) {
	cs := newTestService(t)
	zero := int64(0)
	schedule := &CronSchedule{Kind: "every", EveryMS: &zero}

	result := cs.computeNextRun(schedule, time.Now().UnixMilli())

	if result != nil {
		t.Errorf("expected nil for zero-interval 'every' schedule, got %d", *result)
	}
}

func TestComputeNextRun_Every_NilInterval(t *testing.T) {
	cs := newTestService(t)
	schedule := &CronSchedule{Kind: "every", EveryMS: nil}

	result := cs.computeNextRun(schedule, time.Now().UnixMilli())

	if result != nil {
		t.Errorf("expected nil for nil-interval 'every' schedule, got %d", *result)
	}
}

func TestComputeNextRun_Cron_Valid(t *testing.T) {
	cs := newTestService(t)
	// "* * * * *" fires every minute.
	schedule := &CronSchedule{Kind: "cron", Expr: "* * * * *"}
	nowMS := time.Now().UnixMilli()

	result := cs.computeNextRun(schedule, nowMS)

	if result == nil {
		t.Fatal("expected non-nil result for valid cron expression")
	}
	// Next tick should be within the next 2 minutes.
	diff := *result - nowMS
	if diff <= 0 || diff > 2*60*1000 {
		t.Errorf("next run %d is not within expected window (nowMS=%d, diff=%dms)", *result, nowMS, diff)
	}
}

func TestComputeNextRun_Cron_Invalid(t *testing.T) {
	cs := newTestService(t)
	schedule := &CronSchedule{Kind: "cron", Expr: "not a valid cron expression!!!"}

	result := cs.computeNextRun(schedule, time.Now().UnixMilli())

	if result != nil {
		t.Errorf("expected nil for invalid cron expression, got %d", *result)
	}
}

func TestComputeNextRun_UnknownKind(t *testing.T) {
	cs := newTestService(t)
	schedule := &CronSchedule{Kind: "unknown"}

	result := cs.computeNextRun(schedule, time.Now().UnixMilli())

	if result != nil {
		t.Errorf("expected nil for unknown schedule kind, got %d", *result)
	}
}

// ----------------------------------------------------------------------------
// getNextWakeMS
// ----------------------------------------------------------------------------

func TestGetNextWakeMS_NoJobs(t *testing.T) {
	cs := newTestService(t)

	result := cs.getNextWakeMS()

	if result != nil {
		t.Errorf("expected nil for empty job list, got %d", *result)
	}
}

func TestGetNextWakeMS_AllDisabled(t *testing.T) {
	cs := newTestService(t)
	addEnabledJob(t, cs, "every", new(int64(60_000)))

	// Disable the job.
	jobs := cs.ListJobs(true)
	jobs[0].Enabled = false
	if err := cs.UpdateJob(&jobs[0]); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	result := cs.getNextWakeMS()

	if result != nil {
		t.Errorf("expected nil when all jobs are disabled, got %d", *result)
	}
}

func TestGetNextWakeMS_MultipleJobs(t *testing.T) {
	cs := newTestService(t)

	// Add two jobs with known NextRunAtMS values.
	earlyMS := time.Now().Add(30 * time.Second).UnixMilli()
	lateMS := time.Now().Add(90 * time.Second).UnixMilli()

	cs.mu.Lock()
	cs.store.Jobs = []CronJob{
		makeEnabledJobWithNextRun("job-early", earlyMS),
		makeEnabledJobWithNextRun("job-late", lateMS),
	}
	cs.mu.Unlock()

	result := cs.getNextWakeMS()

	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if *result != earlyMS {
		t.Errorf("expected earliest NextRunAtMS %d, got %d", earlyMS, *result)
	}
}

// ----------------------------------------------------------------------------
// executeJobByID
// ----------------------------------------------------------------------------

func TestExecuteJobByID_Success(t *testing.T) {
	var called []string
	handler := func(_ context.Context, job *CronJob) (string, error) {
		called = append(called, job.ID)
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))

	cs.executeJobByID(job.ID)

	if len(called) != 1 || called[0] != job.ID {
		t.Errorf("handler not called with correct job ID: %v", called)
	}

	jobs := cs.ListJobs(true)
	if len(jobs) == 0 {
		t.Fatal("job was unexpectedly removed")
	}
	if jobs[0].State.LastStatus != "ok" {
		t.Errorf("expected LastStatus 'ok', got %q", jobs[0].State.LastStatus)
	}
	if jobs[0].State.LastRunAtMS == nil {
		t.Error("expected LastRunAtMS to be set")
	}
	// "every" schedule should have a new NextRunAtMS.
	if jobs[0].State.NextRunAtMS == nil {
		t.Error("expected NextRunAtMS to be set after successful 'every' execution")
	}
}

func TestExecuteJobByID_HandlerError(t *testing.T) {
	handlerErr := errors.New("handler failure")
	handler := func(_ context.Context, job *CronJob) (string, error) {
		return "", handlerErr
	}

	cs := newTestServiceWithHandler(t, handler)
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))

	cs.executeJobByID(job.ID)

	jobs := cs.ListJobs(true)
	if len(jobs) == 0 {
		t.Fatal("job was unexpectedly removed")
	}
	if jobs[0].State.LastStatus != "error" {
		t.Errorf("expected LastStatus 'error', got %q", jobs[0].State.LastStatus)
	}
	if jobs[0].State.LastError != handlerErr.Error() {
		t.Errorf("expected LastError %q, got %q", handlerErr.Error(), jobs[0].State.LastError)
	}
}

func TestExecuteJobByID_DeleteAfterRun(t *testing.T) {
	var called []string
	handler := func(_ context.Context, job *CronJob) (string, error) {
		called = append(called, job.ID)
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)

	// "at" schedule sets DeleteAfterRun=true automatically via AddJob.
	futureMS := time.Now().Add(1 * time.Hour).UnixMilli()
	job, err := cs.AddJob("delete-after", CronSchedule{Kind: "at", AtMS: &futureMS}, "msg", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	cs.executeJobByID(job.ID)

	if len(called) != 1 {
		t.Errorf("expected handler called once, got %d", len(called))
	}

	jobs := cs.ListJobs(true)
	for _, j := range jobs {
		if j.ID == job.ID {
			t.Errorf("job was not deleted after DeleteAfterRun execution")
		}
	}
}

func TestExecuteJobByID_JobNotFound(t *testing.T) {
	var called []string
	handler := func(_ context.Context, job *CronJob) (string, error) {
		called = append(called, job.ID)
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)

	// Should not panic and handler should not be called.
	cs.executeJobByID("nonexistent-id")

	if len(called) != 0 {
		t.Errorf("expected handler not to be called for missing job, called: %v", called)
	}
}

// ----------------------------------------------------------------------------
// checkJobs
// ----------------------------------------------------------------------------

func TestCheckJobs_DueJobExecuted(t *testing.T) {
	var called []string
	handler := func(_ context.Context, job *CronJob) (string, error) {
		called = append(called, job.ID)
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))

	// Set NextRunAtMS to the past so the job is due.
	cs.mu.Lock()
	pastMS := time.Now().UnixMilli() - 1000
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == job.ID {
			cs.store.Jobs[i].State.NextRunAtMS = &pastMS
		}
	}
	cs.running = true
	cs.mu.Unlock()

	cs.checkJobs()

	cs.mu.Lock()
	cs.running = false
	cs.mu.Unlock()

	if len(called) != 1 || called[0] != job.ID {
		t.Errorf("expected handler called once with job ID, got: %v", called)
	}
}

func TestCheckJobs_NotDueJobSkipped(t *testing.T) {
	var called []string
	handler := func(_ context.Context, job *CronJob) (string, error) {
		called = append(called, job.ID)
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)
	addEnabledJob(t, cs, "every", new(int64(60_000)))

	// NextRunAtMS is already set to future by AddJob (now + 60s).
	cs.mu.Lock()
	cs.running = true
	cs.mu.Unlock()

	cs.checkJobs()

	cs.mu.Lock()
	cs.running = false
	cs.mu.Unlock()

	if len(called) != 0 {
		t.Errorf("expected handler not called for future job, got: %v", called)
	}
}

func TestCheckJobs_DisabledJobSkipped(t *testing.T) {
	var called []string
	handler := func(_ context.Context, job *CronJob) (string, error) {
		called = append(called, job.ID)
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))

	// Disable the job and set a past NextRunAtMS.
	cs.mu.Lock()
	pastMS := time.Now().UnixMilli() - 1000
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == job.ID {
			cs.store.Jobs[i].Enabled = false
			cs.store.Jobs[i].State.NextRunAtMS = &pastMS
		}
	}
	cs.running = true
	cs.mu.Unlock()

	cs.checkJobs()

	cs.mu.Lock()
	cs.running = false
	cs.mu.Unlock()

	if len(called) != 0 {
		t.Errorf("expected disabled job not to be executed, got: %v", called)
	}
}

func TestCheckJobs_NotRunningBailsEarly(t *testing.T) {
	var called []string
	handler := func(_ context.Context, job *CronJob) (string, error) {
		called = append(called, job.ID)
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))

	// Force past run time but leave running=false.
	cs.mu.Lock()
	pastMS := time.Now().UnixMilli() - 1000
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == job.ID {
			cs.store.Jobs[i].State.NextRunAtMS = &pastMS
		}
	}
	cs.mu.Unlock()

	cs.checkJobs() // cs.running is false — should bail immediately.

	if len(called) != 0 {
		t.Errorf("expected no execution when service is not running, got: %v", called)
	}
}

// ----------------------------------------------------------------------------
// UpdateJob
// ----------------------------------------------------------------------------

func TestUpdateJob_Success(t *testing.T) {
	cs := newTestService(t)
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))

	job.Name = "updated-name"
	if err := cs.UpdateJob(job); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	jobs := cs.ListJobs(true)
	if len(jobs) == 0 {
		t.Fatal("no jobs after update")
	}
	if jobs[0].Name != "updated-name" {
		t.Errorf("expected name 'updated-name', got %q", jobs[0].Name)
	}
	if jobs[0].UpdatedAtMS == 0 {
		t.Error("expected UpdatedAtMS to be set")
	}
}

func TestUpdateJob_NotFound(t *testing.T) {
	cs := newTestService(t)

	phantom := &CronJob{ID: "does-not-exist", Name: "ghost"}
	err := cs.UpdateJob(phantom)

	if err == nil {
		t.Error("expected error for UpdateJob on unknown ID, got nil")
	}
}

// ----------------------------------------------------------------------------
// Start / Stop lifecycle
// ----------------------------------------------------------------------------

func TestStartStop_Lifecycle(t *testing.T) {
	cs := newTestService(t)

	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	cs.mu.RLock()
	running := cs.running
	cs.mu.RUnlock()

	if !running {
		t.Error("expected service to be running after Start")
	}

	cs.Stop()

	cs.mu.RLock()
	running = cs.running
	cs.mu.RUnlock()

	if running {
		t.Error("expected service to be stopped after Stop")
	}
}

func TestStart_IdempotentWhenAlreadyRunning(t *testing.T) {
	cs := newTestService(t)

	if err := cs.Start(); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	defer cs.Stop()

	// Second Start should be a no-op and return nil.
	if err := cs.Start(); err != nil {
		t.Errorf("second Start returned unexpected error: %v", err)
	}
}

func TestStop_IdempotentWhenNotRunning(t *testing.T) {
	cs := newTestService(t)
	// Should not panic.
	cs.Stop()
	cs.Stop()
}

func TestStartStop_JobExecutedDuringRun(t *testing.T) {
	executed := make(chan string, 1)
	handler := func(_ context.Context, job *CronJob) (string, error) {
		executed <- job.ID
		return "ok", nil
	}

	cs := newTestServiceWithHandler(t, handler)
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))

	// Start the service (recomputeNextRuns will set future NextRunAtMS).
	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer cs.Stop()

	// After Start() returns the goroutine is running but the ticker hasn't
	// fired yet (1-second interval). Override NextRunAtMS to the past now so
	// the very next tick sees the job as due.
	cs.mu.Lock()
	pastMS := time.Now().UnixMilli() - 500
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == job.ID {
			cs.store.Jobs[i].State.NextRunAtMS = &pastMS
		}
	}
	cs.mu.Unlock()

	select {
	case id := <-executed:
		if id != job.ID {
			t.Errorf("unexpected job ID executed: %q", id)
		}
	case <-time.After(4 * time.Second):
		t.Error("timed out waiting for job to execute")
	}
}

// ----------------------------------------------------------------------------
// recomputeNextRuns
// ----------------------------------------------------------------------------

func TestRecomputeNextRuns_SetsNextRunForEnabledJobs(t *testing.T) {
	cs := newTestService(t)
	addEnabledJob(t, cs, "every", new(int64(60_000)))

	// Clear NextRunAtMS manually.
	cs.mu.Lock()
	for i := range cs.store.Jobs {
		cs.store.Jobs[i].State.NextRunAtMS = nil
	}
	cs.recomputeNextRuns()
	cs.mu.Unlock()

	jobs := cs.ListJobs(true)
	if jobs[0].State.NextRunAtMS == nil {
		t.Error("expected NextRunAtMS to be set after recomputeNextRuns")
	}
}

func TestRecomputeNextRuns_SkipsDisabledJobs(t *testing.T) {
	cs := newTestService(t)
	addEnabledJob(t, cs, "every", new(int64(60_000)))

	cs.mu.Lock()
	for i := range cs.store.Jobs {
		cs.store.Jobs[i].Enabled = false
		cs.store.Jobs[i].State.NextRunAtMS = nil
	}
	cs.recomputeNextRuns()
	cs.mu.Unlock()

	jobs := cs.ListJobs(true)
	if jobs[0].State.NextRunAtMS != nil {
		t.Error("expected NextRunAtMS to remain nil for disabled job after recomputeNextRuns")
	}
}

// ----------------------------------------------------------------------------
// ListJobs filtering
// ----------------------------------------------------------------------------

func TestListJobs_FilterDisabled(t *testing.T) {
	cs := newTestService(t)
	addEnabledJob(t, cs, "every", new(int64(60_000)))
	j2 := addEnabledJob(t, cs, "every", new(int64(60_000)))

	// Disable j2.
	j2.Enabled = false
	if err := cs.UpdateJob(j2); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	enabled := cs.ListJobs(false)
	if len(enabled) != 1 {
		t.Errorf("expected 1 enabled job, got %d", len(enabled))
	}

	all := cs.ListJobs(true)
	if len(all) != 2 {
		t.Errorf("expected 2 total jobs, got %d", len(all))
	}
}

// ----------------------------------------------------------------------------
// Status
// ----------------------------------------------------------------------------

func TestStatus(t *testing.T) {
	cs := newTestService(t)
	addEnabledJob(t, cs, "every", new(int64(60_000)))
	addEnabledJob(t, cs, "every", new(int64(60_000)))

	status := cs.Status()

	if status["jobs"] != 2 {
		t.Errorf("expected jobs=2, got %v", status["jobs"])
	}
	if status["enabled"] != false {
		t.Errorf("expected enabled=false before Start, got %v", status["enabled"])
	}

	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer cs.Stop()

	status = cs.Status()
	if status["enabled"] != true {
		t.Errorf("expected enabled=true after Start, got %v", status["enabled"])
	}
}

func TestStatus_NextWakeAtMS(t *testing.T) {
	cs := newTestService(t)

	// No jobs — nextWakeAtMS should be a nil *int64.
	status := cs.Status()
	// A nil *int64 stored in map[string]any compares as non-nil interface;
	// type-assert to confirm the underlying pointer is nil.
	if v, ok := status["nextWakeAtMS"].(*int64); ok && v != nil {
		t.Errorf("expected nil *int64 nextWakeAtMS with no jobs, got %d", *v)
	}

	addEnabledJob(t, cs, "every", new(int64(60_000)))
	status = cs.Status()
	v, ok := status["nextWakeAtMS"].(*int64)
	if !ok || v == nil {
		t.Error("expected non-nil *int64 nextWakeAtMS after adding an enabled job")
	}
}

// ----------------------------------------------------------------------------
// helpers
// ----------------------------------------------------------------------------

// newTestService returns a CronService backed by a temp directory.
func newTestService(t *testing.T) *CronService {
	t.Helper()
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")
	return NewCronService(storePath, nil)
}

// newTestServiceWithHandler returns a CronService with the given handler.
func newTestServiceWithHandler(t *testing.T, handler JobHandler) *CronService {
	t.Helper()
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cron", "jobs.json")
	return NewCronService(storePath, handler)
}

// addEnabledJob adds an enabled job with the given schedule kind and returns it.
// kind must be "every"; everyMS is the interval pointer (used only for "every").
func addEnabledJob(t *testing.T, cs *CronService, kind string, everyMS *int64) *CronJob {
	t.Helper()
	schedule := CronSchedule{Kind: kind, EveryMS: everyMS}
	job, err := cs.AddJob("test-job", schedule, "hello", "agent", "cli", "direct", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}
	return job
}

// makeEnabledJobWithNextRun creates an in-memory CronJob with a preset NextRunAtMS.
func makeEnabledJobWithNextRun(id string, nextRunAtMS int64) CronJob {
	return CronJob{
		ID:      id,
		Name:    id,
		Enabled: true,
		Schedule: CronSchedule{
			Kind:    "every",
			EveryMS: new(int64(60_000)),
		},
		State: CronJobState{
			NextRunAtMS: &nextRunAtMS,
		},
	}
}

// --- cronFingerprint tests ---

func baseSchedule() CronSchedule {
	return CronSchedule{Kind: "cron", Expr: "0 * * * *", TZ: "UTC"}
}

func basePayload() CronPayload {
	return CronPayload{Mode: "agent", Message: "self-check", Channel: "slack", To: "C123", PeerKind: "channel"}
}

// TestCronFingerprint_Stable verifies the same definition yields the same hash.
func TestCronFingerprint_Stable(t *testing.T) {
	a := cronFingerprint(baseSchedule(), basePayload())
	b := cronFingerprint(baseSchedule(), basePayload())
	if a == "" {
		t.Fatal("fingerprint is empty")
	}
	if len(a) != 8 {
		t.Fatalf("fingerprint length = %d, want 8", len(a))
	}
	if a != b {
		t.Errorf("same definition produced different fingerprints: %q vs %q", a, b)
	}
}

// TestCronFingerprint_SensitiveToDefinition verifies that changing Schedule or
// Payload changes the hash.
func TestCronFingerprint_SensitiveToDefinition(t *testing.T) {
	base := cronFingerprint(baseSchedule(), basePayload())

	sched := baseSchedule()
	sched.Expr = "0 0 * * *"
	if got := cronFingerprint(sched, basePayload()); got == base {
		t.Errorf("changing Schedule.Expr did not change fingerprint (%q)", got)
	}

	pay := basePayload()
	pay.Message = "different message"
	if got := cronFingerprint(baseSchedule(), pay); got == base {
		t.Errorf("changing Payload.Message did not change fingerprint (%q)", got)
	}

	pay2 := basePayload()
	pay2.Channel = "telegram"
	if got := cronFingerprint(baseSchedule(), pay2); got == base {
		t.Errorf("changing Payload.Channel did not change fingerprint (%q)", got)
	}
}

// TestCronFingerprint_IgnoresNonDefinitionFields verifies Name/Enabled/State/ID/
// timestamps/DeleteAfterRun do NOT participate in the hash (they are not inputs).
func TestCronFingerprint_IgnoresNonDefinitionFields(t *testing.T) {
	// cronFingerprint only takes schedule + payload, so building two jobs that
	// differ only in non-definition fields must yield equal fingerprints.
	j1 := CronJob{
		ID: "id-1", Name: "name one", Enabled: true,
		Schedule: baseSchedule(), Payload: basePayload(),
		State:       CronJobState{LastStatus: "ok"},
		CreatedAtMS: 1, UpdatedAtMS: 2, DeleteAfterRun: true,
	}
	j2 := CronJob{
		ID: "id-2", Name: "name two", Enabled: false,
		Schedule: baseSchedule(), Payload: basePayload(),
		State:       CronJobState{LastStatus: "error", LastError: "boom"},
		CreatedAtMS: 99, UpdatedAtMS: 100, DeleteAfterRun: false,
	}
	f1 := cronFingerprint(j1.Schedule, j1.Payload)
	f2 := cronFingerprint(j2.Schedule, j2.Payload)
	if f1 != f2 {
		t.Errorf("non-definition fields affected fingerprint: %q vs %q", f1, f2)
	}
}

// TestAddJob_PopulatesFingerprint verifies AddJob sets the fingerprint.
func TestAddJob_PopulatesFingerprint(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "jobs.json")
	cs := NewCronService(storePath, nil)
	job, err := cs.AddJob("n", baseSchedule(), "self-check", "agent", "slack", "C123", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}
	if job.Fingerprint == "" {
		t.Fatal("AddJob did not populate Fingerprint")
	}
	want := cronFingerprint(job.Schedule, job.Payload)
	if job.Fingerprint != want {
		t.Errorf("Fingerprint = %q, want %q", job.Fingerprint, want)
	}
}

// TestUpdateJob_RecomputesFingerprint verifies editing the definition changes
// the stored fingerprint.
func TestUpdateJob_RecomputesFingerprint(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "jobs.json")
	cs := NewCronService(storePath, nil)
	job, err := cs.AddJob("n", baseSchedule(), "self-check", "agent", "slack", "C123", "channel", "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}
	orig := job.Fingerprint

	job.Payload.Message = "a wholly different payload"
	if err := cs.UpdateJob(job); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	stored := cs.ListJobs(true)
	var updated *CronJob
	for i := range stored {
		if stored[i].ID == job.ID {
			updated = &stored[i]
			break
		}
	}
	if updated == nil {
		t.Fatal("job not found after update")
	}
	if updated.Fingerprint == orig {
		t.Errorf("UpdateJob did not recompute fingerprint (still %q)", orig)
	}
	if want := cronFingerprint(updated.Schedule, updated.Payload); updated.Fingerprint != want {
		t.Errorf("Fingerprint = %q, want %q", updated.Fingerprint, want)
	}
}

// TestLoadStore_BackfillsFingerprint verifies legacy stores with no fingerprint
// get one populated on load.
func TestLoadStore_BackfillsFingerprint(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "jobs.json")
	legacy := `{"version":1,"jobs":[{"id":"j1","name":"legacy","enabled":true,` +
		`"schedule":{"kind":"cron","expr":"0 * * * *"},` +
		`"payload":{"mode":"agent","message":"hi"},"state":{}}]}`
	if err := os.WriteFile(storePath, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cs := NewCronService(storePath, nil)
	jobs := cs.ListJobs(true)
	if len(jobs) != 1 {
		t.Fatalf("got %d jobs, want 1", len(jobs))
	}
	if jobs[0].Fingerprint == "" {
		t.Error("loadStore did not backfill fingerprint for legacy job")
	}
}

// Stop returns only once a job that was running has finished and its state is
// recorded, so nothing is run or written after it.
func TestStop_WaitsForRunningJob(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	cs := newTestServiceWithHandler(t, func(_ context.Context, _ *CronJob) (string, error) {
		close(started)
		<-release
		return "ok", nil
	})
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))
	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(cs.Stop)
	cs.mu.Lock()
	pastMS := time.Now().UnixMilli() - 500
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == job.ID {
			cs.store.Jobs[i].State.NextRunAtMS = &pastMS
		}
	}
	cs.mu.Unlock()

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not start")
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		releaseOnce.Do(func() { close(release) })
	}()
	cs.Stop()

	jobs := cs.ListJobs(true)
	if len(jobs) != 1 || jobs[0].State.LastStatus != "ok" {
		t.Fatalf("Stop returned before the running job had finished: %+v", jobs)
	}
}

// Stop ends the context of a running job, so a job that is waiting returns
// and Stop is not held for it.
func TestStop_EndsRunningJobContext(t *testing.T) {
	started := make(chan struct{})
	cs := newTestServiceWithHandler(t, func(ctx context.Context, _ *CronJob) (string, error) {
		close(started)
		<-ctx.Done()
		return "stopped", nil
	})
	job := addEnabledJob(t, cs, "every", new(int64(60_000)))
	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(cs.Stop)
	cs.mu.Lock()
	pastMS := time.Now().UnixMilli() - 500
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == job.ID {
			cs.store.Jobs[i].State.NextRunAtMS = &pastMS
		}
	}
	cs.mu.Unlock()

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not start")
	}
	stopped := make(chan struct{})
	go func() {
		cs.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop waited for a job whose context it should have ended")
	}
	if jobs := cs.ListJobs(true); len(jobs) != 1 || jobs[0].State.LastStatus != "ok" {
		t.Fatalf("the job's run was not recorded: %+v", jobs)
	}
}

// AddJob writes the job's billing code and origin in its one write, so a
// job is never stored without them.
func TestAddJob_StoresBillingAndOrigin(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "cron", "jobs.json")
	cs := NewCronService(storePath, nil)
	if _, err := cs.AddJob("job", CronSchedule{Kind: "every", EveryMS: new(int64(60000))}, "msg", "agent", "cli", "direct", "channel", "garden", "alice"); err != nil {
		t.Fatalf("AddJob failed: %v", err)
	}
	// A new service on the same store reads what that write stored.
	jobs := NewCronService(storePath, nil).ListJobs(true)
	if len(jobs) != 1 || jobs[0].Billing != "garden" || jobs[0].Origin != "alice" {
		t.Fatalf("stored jobs = %+v, want one with billing garden and origin alice", jobs)
	}
}
