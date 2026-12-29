package engine

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
)

func (r *Run) dispatchInstructions(kind, task string) []string {
	instructions := append([]string(nil), r.Instructions...)
	if feedback := r.repairFeedback(kind, task); feedback != "" {
		instructions = append(instructions, feedback)
	}
	if r.Goal != nil && r.Goal.Autonomy == "L0" {
		instructions = append(instructions, "Read-only analysis. Use only Jcode read tasks with empty write arrays and report evidence; no code changes.")
	}
	return instructions
}

type workerInput struct {
	instructions, evidence []string
	hash                   string
}

func (r *Run) workerInput(t Task, a *Attempt) (workerInput, error) {
	var input workerInput
	if t.ID == "" || t.ID != a.Task || a.Revision != r.Revision || a.Epoch != r.Epoch {
		return input, errors.New("worker context does not match plan")
	}
	input.instructions = r.dispatchInstructions("worker", t.ID)
	type source struct {
		Task                                                Task
		Attempt, Node, Kind, Origin, Context, Report, Patch string
		Files                                               []string
	}
	var sources []source
	deps, err := r.inputAttempts(t, false)
	if err != nil {
		return workerInput{}, err
	}
	if err := r.verifyReusedInputs(deps); err != nil {
		return workerInput{}, err
	}
	for _, dep := range deps {
		task := r.task(dep.Task)
		if task.ID == "" || !one(dep.Kind, "worker", "reuse") || !dep.Result.Passed || !safeID.MatchString(dep.ID) || dep.Epoch != r.Epoch || task.Candidate != "" {
			return workerInput{}, fmt.Errorf("dependency %s has no current verified result", dep.Task)
		}
		if len(task.Write) > 0 {
			if a.Node != "local" || len(dep.Result.Hash) != 64 || !hashRE.MatchString(dep.Result.Hash) || dep.Result.Patch == "" || len(dep.Result.Files) == 0 {
				return workerInput{}, errors.New("dependency requires a verified local patch")
			}
		} else if dep.Result.Patch != "" || dep.Result.Hash != "" || len(dep.Result.Files) != 0 {
			return workerInput{}, errors.New("unexpected read dependency output")
		}
		sources = append(sources, source{Task: task, Attempt: dep.ID, Node: dep.Node, Kind: dep.Kind, Origin: dep.ReusedFrom, Context: dep.ContextHash, Report: digest([]byte(dep.Result.Text)), Patch: dep.Result.Hash, Files: dep.Result.Files})
	}
	for _, id := range t.Depends {
		dep := r.latest(id)
		input.evidence = append(input.evidence, fmt.Sprintf("%s [%s]: %s", id, dep.ID, trim(dep.Result.Text, 2000)))
	}
	var goalID string
	var goalRevision int
	if r.Goal != nil {
		goalID, goalRevision = r.Goal.ID, r.Goal.Revision
	}
	input.hash = digest(jsonBytes([]any{r.ID, goalID, goalRevision, r.Request.Project, r.Origin, r.Request.Base, r.Revision, r.Epoch, r.ModelPolicy, r.WorkerModel, r.WorkerProtocol, t, input.instructions, input.evidence, sources}))
	return input, nil
}

func (r *Run) verifyWorkerInput(a *Attempt, job *dispatch) error {
	if len(a.ContextHash) != 64 || !hashRE.MatchString(a.ContextHash) {
		return errors.New("worker context missing")
	}
	if a.Revision != r.Revision || a.Epoch > r.Epoch {
		return errors.New("worker context expired")
	}
	if a.Epoch < r.Epoch {
		prior := *r
		if r.CancelRequested {
			prior.Epoch--
		}
		if r.RevisionPending {
			prior.Epoch--
			if len(r.Instructions) == 0 {
				return errors.New("revision instructions missing")
			}
			prior.Instructions = r.Instructions[:len(r.Instructions)-1]
			if r.Goal != nil {
				goal := *r.Goal
				goal.Revision--
				if n := len(goal.History); n > 0 && goal.History[n-1].Cause == "user_revision" {
					goal.History = goal.History[:n-1]
				}
				prior.Goal = &goal
			}
		}
		if prior.Epoch != a.Epoch {
			return errors.New("worker context expired")
		}
		r = &prior
	}
	t := r.task(a.Task)
	input, err := r.workerInput(t, a)
	if err != nil || input.hash != a.ContextHash {
		return errors.New("worker context changed")
	}
	if job != nil && (job.ModelPolicy != "" && job.Revision != a.Revision || !bytes.Equal(jsonBytes(t), jsonBytes(job.Task)) || !slices.Equal(job.Previous, input.evidence) || !slices.Equal(job.Instructions, input.instructions)) {
		return errors.New("saved dispatch context changed")
	}
	return nil
}
