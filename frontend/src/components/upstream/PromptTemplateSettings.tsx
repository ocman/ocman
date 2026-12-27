import { useEffect, useState } from 'react';
import {
  fetchPromptTemplates,
  savePromptTemplates,
  type PromptTemplates,
} from '../../lib/upstreamApi';
import { SaveStatus } from '../SaveStatus';
import { useSaveStatus } from '../../lib/useSaveStatus';
import { Button, TextareaField } from '../Control';
import './PromptTemplateSettings.css';

// Defaults match the Go constants in internal/projectforge/prompt.go.
// Kept in sync manually — these strings are *user-facing defaults*, so a
// change here is a UX choice, not a backend change. The backend's
// fallback applies independently if the user resets without explicit
// "set to default".
const DEFAULT_PR_TEMPLATE = `Please handle PR #{number}: {title}

Author: {author}
Link: {url}
Branch: {branch}

Description:
{body}`;

const DEFAULT_ISSUE_TEMPLATE = `Please handle issue #{number}: {title}

Author: {author}
Link: {url}

Description:
{body}`;

const DEFAULT_REVIEW_TEMPLATE = `Please review PR #{number}: {title}

Author: {author}
Link: {url}
Branch: {branch}

Description:
{body}

Review the changes in this PR: read its diff on the forge. This checkout may be
on another branch, so only use a local diff after verifying that it is at the
head of the PR. Assess correctness, tests, and style, and summarise your
findings as a list of actionable review comments. Do not modify any files.`;

const DEFAULT_FEEDBACK_TEMPLATE = `Please address the review feedback on PR #{number}: {title}

Author: {author}
Link: {url}
Branch: {branch}

Description:
{body}

Make sure this checkout matches the latest head of the PR. Read the reviews and
unresolved comments on the forge, and check which ones are actionable and not
yet addressed. Fix those, run the relevant tests, and summarise what you changed
and what you left alone. Do not merge or force-push without my authorization.`;

const DEFAULT_CHECKS_TEMPLATE = `Please fix the failing checks on PR #{number}: {title}

Author: {author}
Link: {url}
Branch: {branch}

Description:
{body}

Make sure this checkout matches the latest head of the PR. Read the logs of the
failing checks on the forge, fix the causes, run the relevant tests, and
summarise what you changed. Do not merge or force-push without my
authorization.`;

const DEFAULT_CONFLICTS_TEMPLATE = `Please resolve the merge conflicts on PR #{number}: {title}

Author: {author}
Link: {url}
Branch: {branch}
Base branch: {base}

Description:
{body}

Make sure this checkout matches the latest head of the PR. Fetch the current
base branch and resolve the conflicts using the repository's history policy.
Do not discard unrelated changes. Run the relevant tests and summarise the
resolution. Do not merge the PR or force-push without my authorization.`;

const PR_PLACEHOLDERS = 'Placeholders: {number} {title} {body} {url} {branch} {base} {author} {host} {repo}';

/**
 * PromptTemplateSettings is the settings-page editor for the
 * prompt templates used by the PR/Issue sidebar's launch action.
 *
 * Saves on blur (so the user doesn't have to hit a submit button)
 * with a debounced visual confirmation. Reset buttons restore the
 * built-in defaults baked into ocman.
 */
export function PromptTemplateSettings() {
  const [templates, setTemplates] = useState<PromptTemplates>({
    pr: DEFAULT_PR_TEMPLATE,
    issue: DEFAULT_ISSUE_TEMPLATE,
    review: DEFAULT_REVIEW_TEMPLATE,
    feedback: DEFAULT_FEEDBACK_TEMPLATE,
    checks: DEFAULT_CHECKS_TEMPLATE,
    conflicts: DEFAULT_CONFLICTS_TEMPLATE,
  });
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    fetchPromptTemplates()
      .then((t) => {
        if (cancelled) return;
        setTemplates(t);
        setLoaded(true);
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : String(err));
        setLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // Returns the save promise so the calling editor can track its own status.
  const save = async (next: Partial<PromptTemplates>) => {
    setError(null);
    try {
      const updated = await savePromptTemplates(next);
      setTemplates(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      throw err;
    }
  };

  if (!loaded) {
    return (
      <div className="settings-prompt-templates">
        <em>Loading…</em>
      </div>
    );
  }

  return (
    <div className="settings-prompt-templates" data-testid="prompt-templates-settings">
      <TemplateEditor
        label="Issue template"
        value={templates.issue}
        onSave={(v) => save({ issue: v })}
        onReset={() => save({ issue: DEFAULT_ISSUE_TEMPLATE })}
        placeholdersNote="Placeholders: {number} {title} {body} {url} {author} {host} {repo} (no {branch} for issues)"
        testId="issue-template"
      />
      <TemplateEditor
        label="PR review template"
        value={templates.review}
        onSave={(v) => save({ review: v })}
        onReset={() => save({ review: DEFAULT_REVIEW_TEMPLATE })}
        placeholdersNote={PR_PLACEHOLDERS}
        testId="review-template"
      />
      <TemplateEditor
        label="PR feedback template"
        value={templates.feedback}
        onSave={(v) => save({ feedback: v })}
        onReset={() => save({ feedback: DEFAULT_FEEDBACK_TEMPLATE })}
        placeholdersNote={PR_PLACEHOLDERS}
        testId="feedback-template"
      />
      <TemplateEditor
        label="PR failing checks template"
        value={templates.checks}
        onSave={(v) => save({ checks: v })}
        onReset={() => save({ checks: DEFAULT_CHECKS_TEMPLATE })}
        placeholdersNote={PR_PLACEHOLDERS}
        testId="checks-template"
      />
      <TemplateEditor
        label="PR conflicts template"
        value={templates.conflicts}
        onSave={(v) => save({ conflicts: v })}
        onReset={() => save({ conflicts: DEFAULT_CONFLICTS_TEMPLATE })}
        placeholdersNote={PR_PLACEHOLDERS}
        testId="conflicts-template"
      />
      <TemplateEditor
        label="General PR template"
        value={templates.pr}
        onSave={(v) => save({ pr: v })}
        onReset={() => save({ pr: DEFAULT_PR_TEMPLATE })}
        placeholdersNote={`Used when an agent launches a PR session with the "handle" task. ${PR_PLACEHOLDERS}`}
        testId="pr-template"
      />
      {error && <div className="settings-prompt-templates-error">{error}</div>}
    </div>
  );
}

interface TemplateEditorProps {
  label: string;
  value: string;
  onSave: (next: string) => Promise<void>;
  onReset: () => Promise<void>;
  placeholdersNote: string;
  testId: string;
}

function TemplateEditor({ label, value, onSave, onReset, placeholdersNote, testId }: TemplateEditorProps) {
  const [draft, setDraft] = useState(value);
  const { state, track } = useSaveStatus();
  // Sync when the parent's persisted value changes (e.g. after Reset).
  const [prevValue, setPrevValue] = useState(value);
  if (prevValue !== value) {
    setPrevValue(value);
    setDraft(value);
  }

  return (
    <div className="settings-prompt-template" data-testid={`prompt-template-${testId}`}>
      <div className="settings-prompt-template-header">
        <label>{label}</label>
        <SaveStatus state={state} />
        <Button type="button" size="small" onClick={() => void track(() => onReset())} data-testid={`prompt-template-${testId}-reset`}>
          Reset to default
        </Button>
      </div>
      <TextareaField
        aria-label={label}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={() => {
          if (draft !== value) void track(() => onSave(draft));
        }}
        rows={10}
        spellCheck={false}
      />
      <div className="settings-prompt-template-note">{placeholdersNote}</div>
    </div>
  );
}
