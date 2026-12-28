package agent

import (
	"context"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

type trackedWorkerKind int

const (
	trackedTurnWorker trackedWorkerKind = iota
	trackedAuxWorker
	trackedLoopWorker
)

const (
	agentRunDrainTimeout    = 10 * time.Second
	agentRunAllDrainTimeout = 4 * time.Second
	agentCloseDrainTimeout  = 15 * time.Second
)

func (al *AgentLoop) ensureWorkerTracker() {
	if al == nil {
		return
	}
	al.workerInitOnce.Do(func() {
		al.workerCond = sync.NewCond(&al.workerMu)
		al.lifecycleCtx, al.lifecycleCancel = context.WithCancel(context.Background())
	})
}

func (al *AgentLoop) backgroundContext() context.Context {
	if al == nil {
		return context.Background()
	}
	al.ensureWorkerTracker()
	al.runCancelMu.Lock()
	runCtx := al.runCtx
	al.runCancelMu.Unlock()
	if runCtx != nil {
		return runCtx
	}
	return al.lifecycleCtx
}

func (al *AgentLoop) isWorkerStopping() bool {
	if al == nil {
		return false
	}
	al.ensureWorkerTracker()
	al.workerMu.Lock()
	defer al.workerMu.Unlock()
	return al.workerStopping
}

func (al *AgentLoop) goTracked(kind trackedWorkerKind, fn func()) bool {
	if al == nil || fn == nil {
		return false
	}
	al.ensureWorkerTracker()
	al.workerMu.Lock()
	if al.workerClosed || (al.workerStopping && kind == trackedTurnWorker) {
		al.workerMu.Unlock()
		return false
	}
	al.workerCount++
	if kind == trackedLoopWorker {
		al.loopWorkerCount++
	}
	al.workerMu.Unlock()

	go func() {
		defer al.finishTrackedWorker(kind)
		fn()
	}()
	return true
}

func (al *AgentLoop) finishTrackedWorker(kind trackedWorkerKind) {
	al.workerMu.Lock()
	if al.workerCount > 0 {
		al.workerCount--
	}
	if kind == trackedLoopWorker && al.loopWorkerCount > 0 {
		al.loopWorkerCount--
	}
	al.workerCond.Broadcast()
	al.workerMu.Unlock()
}

func (al *AgentLoop) waitForTrackedWorkers(ctx context.Context, nonLoopOnly bool) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	al.ensureWorkerTracker()

	pending := func() int {
		if nonLoopOnly {
			count := al.workerCount - al.loopWorkerCount
			if count < 0 {
				return 0
			}
			return count
		}
		return al.workerCount
	}

	al.workerMu.Lock()
	defer al.workerMu.Unlock()
	if pending() == 0 {
		return true
	}

	stopCtx := context.AfterFunc(ctx, func() {
		al.workerMu.Lock()
		al.workerCond.Broadcast()
		al.workerMu.Unlock()
	})
	defer stopCtx()

	for pending() > 0 && ctx.Err() == nil {
		al.workerCond.Wait()
	}
	return pending() == 0
}

// WaitForWorkers waits for tracked turn and turn-spawned auxiliary work to
// finish before the caller closes shared resources such as the message bus.
// Long-running loops stop when the lifecycle is canceled by Close.
func (al *AgentLoop) WaitForWorkers(ctx context.Context) bool {
	return al.waitForTrackedWorkers(ctx, true)
}

func (al *AgentLoop) stopTrackingNewWorkers() {
	al.ensureWorkerTracker()
	al.workerMu.Lock()
	al.workerStopping = true
	al.workerMu.Unlock()
}

func (al *AgentLoop) sealTrackedWorkers() {
	al.ensureWorkerTracker()
	al.workerMu.Lock()
	al.workerClosed = true
	al.workerMu.Unlock()
}

func (al *AgentLoop) cancelLifecycle() {
	al.ensureWorkerTracker()
	al.lifecycleCancel()
}

func (al *AgentLoop) setRunContext(ctx context.Context, cancel context.CancelFunc) {
	al.runCancelMu.Lock()
	al.runCtx = ctx
	al.runCancel = cancel
	al.runCancelMu.Unlock()
}

func (al *AgentLoop) clearRunCancel() {
	al.runCancelMu.Lock()
	al.runCtx = nil
	al.runCancel = nil
	al.runCancelMu.Unlock()
}

func (al *AgentLoop) cancelRun() {
	al.runCancelMu.Lock()
	cancel := al.runCancel
	al.runCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (al *AgentLoop) drainWorkersOnRunExit() {
	nonLoopCtx, nonLoopCancel := context.WithTimeout(context.Background(), agentRunDrainTimeout)
	if !al.waitForTrackedWorkers(nonLoopCtx, true) {
		logger.WarnCF("agent", "Run exiting with active workers still running after grace period", map[string]any{
			"grace_period": agentRunDrainTimeout.String(),
		})
	}
	nonLoopCancel()

	al.sealTrackedWorkers()
	al.cancelRun()
	allCtx, allCancel := context.WithTimeout(context.Background(), agentRunAllDrainTimeout)
	if !al.waitForTrackedWorkers(allCtx, false) {
		logger.WarnCF("agent", "Run exiting with tracked workers still active after grace period", map[string]any{
			"grace_period": agentRunAllDrainTimeout.String(),
		})
	}
	allCancel()
}
