# Choose the platform in the model picker

A model belongs to a platform and to an account on it. A new conversation therefore needs a platform, an account and a model that fit together.

## Decision

The model picker is the one place to choose all three. It has a tab at the side for each platform account on the selected machine, and one for favourites.

- **Picking a model also picks its account.** There is no separate platform choice next to the message box.
- **Looking around changes nothing.** Switching tabs does not change the draft until the user picks a model.
- **Favourites combine accounts,** so a user can switch between often-used models without looking for the platform first.
- **A saved model includes its platform.** References without one mean OpenCode, so references from before ocman supported other platforms keep working.
- **The machine is chosen separately.**
- **The same picker switches an existing conversation** to another platform ([ADR 0044](0044-switch-platforms-within-a-conversation.md)).
- **The list opens at once.** The backend saves the last complete list of each account in its database and answers every picker from it: an existing session, a new conversation, another account's tab and favourites. A list more than five minutes old is refreshed in the background. If the result differs, open pickers are told to read again. The picker waits only for an account without any saved list, or a session ocman does not know yet.
- **Only the backend keeps lists.** The browser does not cache model lists, so there is one place where a list can be old. The exception is a new conversation's last prepared setup, which the browser keeps with its agents, defaults and models.
- **A borrowed list is stripped.** Models can differ per directory and session. Until its own list is read, a session or directory shows the account's last list without another session's default and recent models, or another directory's reasoning levels and availability.
- **A list never stands in for a session check.** ocman first has to know that the account has the session. If it does not, for example for a session on another machine that is missing from its listing, the first read waits for that machine. Later reads use the saved list while the machine stays connected. If the session does not exist, there is no list. A session removed on the other machine itself can keep its list until the next refresh asks that machine.

A default account for new conversations is set under the platform connections ([ADR 0023](0023-give-each-platform-account-a-named-connection.md)).

## Consequences

A list can briefly miss a new model or show a removed one, and can change while it is open. If the platform stops answering, the picker keeps showing the last list. The cached list is for choosing only: starting a conversation still waits for the account's own catalog.

An account that is not available cannot be selected, and ocman does not replace it with another one by itself. Usage is described in [Platform connections](../platforms/platform-connections.md#use-the-model-picker-with-a-keyboard).
