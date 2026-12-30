# Read answers aloud in the browser

Some users want to listen to an answer instead of reading it.

## Decision

The browser reads answers aloud with its built-in voices. Ocman runs no speech server and stores no audio.

- **Only the final answer is spoken.** Reasoning, progress messages, tool calls, code blocks and images are skipped.
- **It starts by hand.** The user can turn on automatic reading for new answers in the open session. That is off by default, applies to one browser and never replays old answers.
- **It stops** when the user sends a message, leaves the session or presses stop.
- **A local voice is preferred.** Voices that work online are marked, because they can send the answer to their provider.

Ocman does not turn speech into text. It once had dictation, in the browser and through a local speech program, and removed it because open-source tools do that better.

## Consequences

The voices and their quality depend on the browser and operating system. Browsers without speech support do not show the button, and some block automatic reading. Usage is described in [Read answers aloud](../features/read-aloud.md).
