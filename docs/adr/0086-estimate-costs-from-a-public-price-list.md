# Estimate costs from a public price list

Not every platform reports what a request cost. To compare models and sessions, ocman needs prices for many models.

## Decision

Ocman downloads the public price list that the LiteLLM project maintains, and calculates estimates from the stored token counts.

- **Prices are not saved with the history.** They are applied when a page is shown, so a new price also applies to older use.
- **Reading, writing and cached tokens have their own prices.**
- **The closest name is used.** If a model has no exact entry, ocman takes the most specific entry that matches its name, for example without the version date.
- **Estimates stay separate** from amounts that an account reports and from subscription quotas.
- **Without prices, ocman keeps working.** It logs a warning and shows no estimated cost.

## Consequences

Estimates can differ from the bill: prices change, and a matched name can be wrong. Ocman contacts GitHub to download the list, and reads it once each time it starts.
