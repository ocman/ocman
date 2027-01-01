# Handle keyboard shortcuts in one place

On a Mac, the Option key with a letter types a special character. A shortcut that uses it can put that character in the message the user is writing. Handling this separately in each component is easy to get wrong.

## Decision

Shortcuts register in one place, and one listener for the whole window handles them.

- **Shortcuts use the physical key,** not the character it produces. They therefore also work with Option on a Mac.
- **A matched shortcut never types anything.** The browser's own action is always blocked.
- **The help dialog is made from the registered shortcuts,** so it matches what works on the page.
- **Users can change the keys.** The backend stores them. Shortcuts stay inactive until they have loaded.
- **Ctrl and Command are not available** for these shortcuts.
- **Ocman's shortcuts win** over one that a plugin asks for.
- **Stopping the running turn takes two Escape presses within 700ms.** Escape also closes dialogs and menus, and with a single press, closing the model picker could stop the conversation. A press that closes a dialog, popover or phone panel does not count. The Stop button names the shortcut in its title and still works with one click.

## Consequences

On a keyboard with another layout, the letter shown in the help can differ from the letter on the key. Some components, such as permission and question prompts and the composer's double Escape, still handle their own keys outside this list.
