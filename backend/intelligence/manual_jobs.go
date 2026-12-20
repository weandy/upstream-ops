package intelligence

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

const (
	ManualJobStatusRunning        = "running"
	ManualJobStatusDone           = "done"
	ManualJobStatusFailed         = "failed"
	ManualJobStatusBudgetExceeded = "budget_exceeded"

	manualJobRetention = 15 * time.Minute
)

// ManualRunJob 描述一次手动触发的异步探测任务（支持单插件或目标下全部已启用插件）。
type ManualRunJob struct {
	JobID           string                        `json:"job_id"`
	TargetID        uint                          `json:"target_id"`
	DetectorKey     string                        `json:"detector_key,omitempty"`
	RetestOf        string                        `json:"retest_of_run_uuid,omitempty"`
	Status          string                        `json:"status"`
	Total           int                           `json:"total"`
	Completed       int                           `json:"completed"`
	CurrentDetector string                        `json:"current_detector,omitempty"`
	Result          *DetectorRunResult            `json:"result,omitempty"`
	Results         map[string]*DetectorRunResult `json:"results,omitempty"`
	Error           string                        `json:"error,omitempty"`
	StartedAt       time.Time                     `json:"started_at"`
	FinishedAt      *time.Time                    `json:"finished_at,omitempty"`
	ElapsedMS       int64                         `json:"elapsed_ms"`
}

type ManualJobProgress struct {
	Status    string `json:"status"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
	updatedAt time.Time
}

// 优先展示正在执行的手动任务，否则取最近结束的任务。仅复制进度，避免带出检测结果。
func (s *Service) manualJobProgress(now time.Time) map[uint]*ManualJobProgress {
	s.manualJobsMu.Lock()
	defer s.manualJobsMu.Unlock()
	s.pruneExpiredManualJobsLocked(now)
	progress := make(map[uint]*ManualJobProgress)
	for _, job := range s.manualJobs {
		if job == nil {
			continue
		}
		updated := job.StartedAt
		if job.FinishedAt != nil {
			updated = *job.FinishedAt
		}
		if prev := progress[job.TargetID]; prev != nil {
			running := job.Status == ManualJobStatusRunning
			prevRunning := prev.Status == ManualJobStatusRunning
			if prevRunning && !running || prevRunning == running && !updated.After(prev.updatedAt) {
				continue
			}
		}
		progress[job.TargetID] = &ManualJobProgress{
			Status: job.Status, Completed: job.Completed, Total: job.Total, updatedAt: updated,
		}
	}
	return progress
}

func (s *Service) detachedRunContext() context.Context {
	s.runnerMu.Lock()
	ctx := s.shutdownCtx
	s.runnerMu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func cloneManualRunJob(src *ManualRunJob, now time.Time) *ManualRunJob {
	if src == nil {
		return nil
	}
	cp := *src
	if src.FinishedAt != nil {
		ts := *src.FinishedAt
		cp.FinishedAt = &ts
		cp.ElapsedMS = max(int64(0), ts.Sub(src.StartedAt).Milliseconds())
	} else {
		cp.ElapsedMS = max(int64(0), now.Sub(src.StartedAt).Milliseconds())
	}
	if src.Result != nil {
		r := *src.Result
		cp.Result = &r
	}
	if src.Results != nil {
		cp.Results = make(map[string]*DetectorRunResult, len(src.Results))
		for k, v := range src.Results {
			if v != nil {
				r := *v
				cp.Results[k] = &r
			}
		}
	}
	return &cp
}

func (s *Service) pruneExpiredManualJobsLocked(now time.Time) {
	for id, job := range s.manualJobs {
		if job == nil || job.FinishedAt == nil {
			continue
		}
		if now.Sub(*job.FinishedAt) > manualJobRetention {
			delete(s.manualJobs, id)
		}
	}
}

// StartRetestJob runs the same recorded model and reasoning effort with the current probe configuration.
func (s *Service) StartRetestJob(runUUID string) (*ManualRunJob, error) {
	run, err := s.Runs.FindByUUID(runUUID)
	if err != nil {
		return nil, err
	}
	if !canRetestRun(run) {
		return nil, fmt.Errorf("该检测记录不能复测")
	}
	effort := run.ReasoningEffort
	if strings.TrimSpace(effort) == "" {
		effort = "omit"
	}
	return s.StartManualRunJob(run.TargetID, run.DetectorKey, RunOptions{
		ModelOverride: run.ModelName, ReasoningOverride: effort, retestOf: run.RunUUID,
	})
}

// StartManualRunJob 异步启动一次手动探测任务（脱钩于前端 HTTP 连接，彻底规避 CDN/代理读超时导致的误取消）。
func (s *Service) StartManualRunJob(targetID uint, detectorKey string, opts RunOptions) (*ManualRunJob, error) {
	if _, err := s.GetTarget(targetID); err != nil {
		return nil, err
	}
	key := strings.TrimSpace(detectorKey)
	var enabledKeys []string
	if key != "" {
		if _, ok := s.Registry.Get(key); !ok {
			return nil, fmt.Errorf("unknown detector_key %q", key)
		}
	} else {
		cfgs, err := s.Configs.ListByTarget(targetID)
		if err != nil {
			return nil, err
		}
		for _, cfg := range cfgs {
			if cfg.Enabled {
				enabledKeys = append(enabledKeys, cfg.DetectorKey)
			}
		}
	}

	keys := enabledKeys
	previewOpts := RunOptions{Manual: true}
	if key != "" {
		keys = []string{key}
		previewOpts = opts
		previewOpts.Manual = true
	}
	if err := s.preflight(targetID, keys, previewOpts); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	job := &ManualRunJob{
		JobID:       uuid.NewString(),
		TargetID:    targetID,
		DetectorKey: key,
		RetestOf:    opts.retestOf,
		Status:      ManualJobStatusRunning,
		StartedAt:   now,
	}
	if key != "" {
		job.Total = 1
		job.CurrentDetector = key
	} else {
		job.Total = len(enabledKeys)
		job.Results = make(map[string]*DetectorRunResult, len(enabledKeys))
		if len(enabledKeys) == 0 {
			fin := now
			job.Status = ManualJobStatusDone
			job.FinishedAt = &fin
			s.manualJobsMu.Lock()
			if s.manualJobs == nil {
				s.manualJobs = make(map[string]*ManualRunJob)
			}
			s.pruneExpiredManualJobsLocked(now)
			s.manualJobs[job.JobID] = job
			snap := cloneManualRunJob(job, now)
			s.manualJobsMu.Unlock()
			return snap, nil
		}
		job.CurrentDetector = enabledKeys[0]
	}

	s.manualJobsMu.Lock()
	if s.manualJobs == nil {
		s.manualJobs = make(map[string]*ManualRunJob)
	}
	s.pruneExpiredManualJobsLocked(now)
	if opts.retestOf != "" {
		for _, running := range s.manualJobs {
			if running.RetestOf == opts.retestOf && running.Status == ManualJobStatusRunning {
				snap := cloneManualRunJob(running, now)
				s.manualJobsMu.Unlock()
				return snap, nil
			}
		}
	}
	s.manualJobs[job.JobID] = job
	snap := cloneManualRunJob(job, now)
	s.manualJobsMu.Unlock()

	runOpts := opts
	runOpts.Manual = true
	runOpts.executionUUID = job.JobID
	runOpts.runUUID = uuid.NewString()

	s.jobWG.Add(1)
	go func() {
		defer s.jobWG.Done()
		ctx := s.detachedRunContext()

		if key != "" {
			res, execErr := s.ExecuteDetector(ctx, targetID, key, runOpts)
			if budgetStopped(execErr) {
				s.finishBudgetJob(job, execErr)
				return
			}
			if runOpts.retestOf != "" {
				if execErr != nil {
					res = &DetectorRunResult{Status: storage.IntelligenceStatusError, Summary: "复测失败", ErrorMessage: execErr.Error()}
				}
				run := intelligenceRunFromResult(targetID, key, runOpts.ModelOverride, runOpts.ReasoningOverride, res)
				run.RunUUID = runOpts.runUUID
				execErr = s.Runs.AppendRetest(runOpts.retestOf, run)
				if execErr == nil && res.Status == storage.IntelligenceStatusNormal {
					s.notifyPublicDataChanged()
				}
			}
			finished := time.Now().UTC()
			s.manualJobsMu.Lock()
			job.Completed = 1
			job.CurrentDetector = ""
			job.FinishedAt = &finished
			if execErr != nil {
				job.Status = ManualJobStatusFailed
				job.Error = execErr.Error()
			} else {
				job.Status = ManualJobStatusDone
				job.Result = res
			}
			s.manualJobsMu.Unlock()
			return
		}

		for _, detKey := range enabledKeys {
			s.manualJobsMu.Lock()
			job.CurrentDetector = detKey
			s.manualJobsMu.Unlock()

			res, execErr := s.ExecuteDetector(ctx, targetID, detKey, RunOptions{Manual: true, executionUUID: job.JobID})
			if budgetStopped(execErr) {
				s.finishBudgetJob(job, execErr)
				return
			}
			if execErr != nil {
				res = &DetectorRunResult{
					Status:       storage.IntelligenceStatusError,
					Summary:      "执行失败",
					ErrorMessage: execErr.Error(),
				}
			}

			s.manualJobsMu.Lock()
			job.Results[detKey] = res
			job.Completed++
			s.manualJobsMu.Unlock()
		}

		finished := time.Now().UTC()
		s.manualJobsMu.Lock()
		job.CurrentDetector = ""
		job.Status = ManualJobStatusDone
		job.FinishedAt = &finished
		s.manualJobsMu.Unlock()
	}()

	return snap, nil
}

func (s *Service) finishBudgetJob(job *ManualRunJob, err error) {
	s.manualJobsMu.Lock()
	defer s.manualJobsMu.Unlock()
	finished := time.Now().UTC()
	job.CurrentDetector = ""
	job.FinishedAt = &finished
	job.Status = ManualJobStatusFailed
	if errors.Is(err, ErrBudgetExceeded) {
		job.Status = ManualJobStatusBudgetExceeded
	}
	job.Error = err.Error()
}

// GetManualRunJob 查询指定异步手动探测任务的实时进度或最终结果。
func (s *Service) GetManualRunJob(jobID string) (*ManualRunJob, bool) {
	id := strings.TrimSpace(jobID)
	if id == "" {
		return nil, false
	}
	now := time.Now().UTC()
	s.manualJobsMu.Lock()
	defer s.manualJobsMu.Unlock()
	s.pruneExpiredManualJobsLocked(now)
	job, ok := s.manualJobs[id]
	if !ok || job == nil {
		return nil, false
	}
	return cloneManualRunJob(job, now), true
}
