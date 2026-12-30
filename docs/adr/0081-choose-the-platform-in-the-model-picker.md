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
- **The list opens at once.** For an existing session, ocman shows the last known list and refreshes it in the background when it is more than five minutes old.

A default account for new conversations is set under the platform connections ([ADR 0023](0023-give-each-platform-account-a-named-connection.md)).

## Consequences

A list can briefly miss a new model. An account that is not available cannot be selected, and ocman does not replace it with another one by itself. Usage is described in [Platform connections](../platforms/platform-connections.md#use-the-model-picker-with-a-keyboard).
