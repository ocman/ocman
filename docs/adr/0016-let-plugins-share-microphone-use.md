# Let plugins share microphone use

A voice plugin that listens in an ocman browser tab looks like a meeting to a recorder plugin: macOS reports only that the browser is using the microphone. Neither plugin can tell the other, because plugins have no way to exchange state.

## Decision

`microphone.v1` lets a plugin claim that it is using a microphone, and lets another plugin on the same machine read those claims.

- **It is information, not a lock.** Recording a meeting while talking to a session can be intended. Ocman never grants, orders or refuses use of a device. Each plugin decides how to react.
- **A claim says how the audio is captured.** `browser` or `native` tells a reader which app the operating system will name.
- **Claims are short-lived.** They end after 30 seconds without renewal, and when the plugin disconnects. A crash cannot leave the microphone "in use".
- **Claiming and reading have separate grants.** A plugin that only claims cannot see what others do.

## Considered and left out

- **A file shared by the two plugins.** It needs a private path and format that every further plugin has to know, and cleanup after a crash.
- **General messages between plugins.** That needs addressing, delivery and trust rules, which one shared fact does not justify.
- **Detecting use in ocman itself.** Audio device inspection is platform-specific and still cannot separate two uses inside one browser.

## Consequences

A reader cannot separate a claimed browser microphone from another use in the same browser, such as a meeting in a second tab. A claim also does not say on which computer the browser runs.
