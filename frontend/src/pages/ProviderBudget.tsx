import type { ProviderBudget as Budget } from '../lib/api.providerUsage';
import { formatCurrency, formatSubscriptionResetDate } from '../lib/format';
import { providerUsageLevel } from '../lib/providerUsageLevel';
import { useQuotaElapsed } from '../lib/useQuotaElapsed';
import { UsageWindowProgress } from './UsageWindowProgress';

export function ProviderBudget({ budget }: { budget: Budget }) {
  const percent = budget.limitUSD > 0 ? Math.max(0, Math.min(100, budget.spentUSD / budget.limitUSD * 100)) : 100;
  const elapsed = useQuotaElapsed(budget.name, budget.resetsAt);
  return (
    <div className="subscription-window" data-usage-level={providerUsageLevel(percent, elapsed)}>
      <div className="subscription-window-label">
        <strong>{budget.name}</strong>
        <span>{formatCurrency(budget.remainingUSD, 2)} remaining</span>
      </div>
      <UsageWindowProgress label={`${budget.name} budget usage`} usedPercent={percent} elapsed={elapsed} />
      {budget.description && <span className="subscription-status">{budget.description}</span>}
      <span className="subscription-status">{formatCurrency(budget.spentUSD, 2)} of {formatCurrency(budget.limitUSD, 2)} used</span>
      {budget.resetsAt && <span className="subscription-reset">Resets <time dateTime={budget.resetsAt}>{formatSubscriptionResetDate(budget.resetsAt)}</time></span>}
    </div>
  );
}
