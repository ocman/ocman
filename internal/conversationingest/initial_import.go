package conversationingest

import (
	"context"
	"time"
)

const initialImportKey = "initial-import"

// OnboardingCompleted wakes only workers waiting for the archive decision.
// Closing once also covers a commit racing the worker's pending-state read.
func (m *Module) OnboardingCompleted() {
	m.choiceOnce.Do(func() { close(m.choiceSaved) })
}

func (w *sourceWorker) finalizeAfterChoice(ctx context.Context) {
	w.awaitChoice = nil
	err := w.completeInitialImport(ctx)
	w.readiness(err == nil)
	if err != nil {
		w.reportPass(err)
		// A racing runtime update can invalidate the archive transaction.
		// Retry from stored history even if the journal stays quiet.
		w.awaitChoice = time.After(w.module.deps.PollInterval)
	}
}

// Record eligibility before the first content write, so restarting a partial
// import does not mistake it for an existing installation. Upgrades opt out.
func (w *sourceWorker) prepareInitialImport(ctx context.Context, saved map[string]string) error {
	w.initialImport = saved[initialImportKey]
	if w.initialImport != "" {
		return nil
	}
	w.initialImport = "done"
	if len(saved) == 0 && w.module.deps.OnInitialImport != nil {
		sessions, err := w.module.deps.Store.Sessions(ctx, w.instance.ID)
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			w.initialImport = "pending"
		}
	}
	return w.module.deps.Store.SetSourceState(ctx, w.instance.ID, initialImportKey, w.initialImport)
}

func (w *sourceWorker) completeInitialImport(ctx context.Context) error {
	if w.initialImport != "pending" || w.module.deps.OnInitialImport == nil {
		return nil
	}
	if pending := w.module.deps.InitialImportPending; pending != nil {
		wait, err := pending(ctx, w.source.AdapterID)
		if wait && err == nil {
			w.awaitChoice = w.module.choiceSaved
		}
		if err != nil || wait {
			return err
		}
	}
	sessions, err := w.module.deps.Store.Sessions(ctx, w.instance.ID)
	if err != nil {
		return err
	}
	if err := w.module.deps.OnInitialImport(ctx, w.source.AdapterID, sessions); err != nil {
		return err
	}
	if err := w.module.deps.Store.SetSourceState(ctx, w.instance.ID, initialImportKey, "done"); err != nil {
		return err
	}
	w.initialImport = "done"
	w.awaitChoice = nil
	return nil
}
