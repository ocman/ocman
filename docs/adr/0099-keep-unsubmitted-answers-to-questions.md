# Keep unsubmitted answers to questions

An agent can ask several questions at once, which the user answers one step at a time. Nothing is sent until the last step. The answers used to exist only while the prompt was on screen, so opening another session halfway through lost them.

## Decision

The browser keeps the answers to a question prompt until they are submitted.

- **Everything the user entered is kept:** picked options, typed text, skipped questions and the current step. Returning to the session, or reloading the page, continues where the user stopped.
- **Answers are stored in the browser tab,** next to the pending question that is already kept there. The agent and the server see nothing before the user submits.
- **Answers belong to one request and its exact questions.** A follow-up question, or a different question with the same request ID, starts empty.
- **A successful reply or dismissal removes them.** A failed one keeps them, so the user can try again.

## Consequences

Unsubmitted answers are not shared between tabs, browsers or devices, and closing the tab loses them. When a question is answered elsewhere, its unsubmitted answers can stay in the tab's storage until the tab closes, but are not used again. If the browser blocks storage, answers last only while the prompt is on screen.
