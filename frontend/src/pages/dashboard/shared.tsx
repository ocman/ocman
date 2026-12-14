/**
 * Shared sub-components and constants used by multiple Dashboard tab components.
 */
import type { CSSProperties, ReactNode } from 'react';
import { Skeleton } from '../../components/Skeleton';
import { Pagination } from '../../components/Pagination';
import './shared.css';

// ---------------------------------------------------------------------------
// MetricCard
// ---------------------------------------------------------------------------

export function MetricCard({ label, value, subvalue, tone }: { label: string; value: string; subvalue?: string; tone: 'blue' | 'green' | 'purple' | 'orange' }) {
  return (
    <div className="stat-card">
      <div className="label">{label}</div>
      <div className={`value ${tone}`}>{value}</div>
      {subvalue ? <div className="metrics-subvalue">{subvalue}</div> : null}
    </div>
  );
}

// ---------------------------------------------------------------------------
// ChartCard
// ---------------------------------------------------------------------------

/** `bodyHeight` sizes the plot to its content, e.g. one row per agent. */
export function ChartCard({ title, children, actions, caption, style, bodyHeight }: { title: string; actions?: ReactNode; caption?: ReactNode; children: ReactNode; style?: CSSProperties; bodyHeight?: number }) {
  return (
    <div className={`chart-card metrics-chart-card${bodyHeight ? ' metrics-chart-card-auto' : ''}`} style={style}>
      {actions ? <div className="an-heading"><h3>{title}</h3>{actions}</div> : <h3>{title}</h3>}
      <div className="metrics-chart-body" style={bodyHeight ? { height: bodyHeight } : undefined}>{children}</div>
      {caption && <div className="an-caption">{caption}</div>}
    </div>
  );
}

export function ChartSkeleton({ label }: { label: string }) {
  return (
    <div className="chart-card metrics-chart-card" role="status" aria-label={label}>
      <Skeleton className="oc-skeleton-line-lg" style={{ width: '43%', marginBottom: 20 }} />
      <Skeleton style={{ width: '100%', height: 260 }} />
    </div>
  );
}

export function ChartSlot({ isLoading, label, children }: { isLoading: boolean; label: string; children: ReactNode }) {
  return isLoading ? <ChartSkeleton label={label} /> : children;
}

export function ChartSkeletons({ labels }: { labels: string[] }) {
  return (
    <div className="metrics-chart-grid">
      {labels.map((label) => <ChartSkeleton key={label} label={label} />)}
    </div>
  );
}

export function MetricCardsSkeleton({ cards, label }: { cards: number; label: string }) {
  return (
    <div className="metrics-summary-grid" role="status" aria-label={label}>
      {Array.from({ length: cards }, (_, index) => <div key={index} className="stat-card">
        <Skeleton className="oc-skeleton-line" style={{ width: '55%', marginBottom: 12 }} />
        <Skeleton className="oc-skeleton-line-lg" style={{ width: '38%' }} />
      </div>)}
    </div>
  );
}

// ---------------------------------------------------------------------------
// MetricsPagination
// ---------------------------------------------------------------------------

/**
 * Prev / "Page N / M" / Next footer for the Stats log tables. Renders
 * nothing when everything fits on one page. `page` is 0-based.
 */
export function MetricsPagination({
  page,
  pageSize,
  total,
  onChange,
}: {
  page: number;
  pageSize: number;
  total: number;
  onChange: (page: number) => void;
}) {
  if (total <= pageSize) return null;
  const lastPage = Math.ceil(total / pageSize);
  return (
    <Pagination
      className="metrics-pagination"
      previousDisabled={page === 0}
      nextDisabled={(page + 1) * pageSize >= total}
      onPrevious={() => onChange(page - 1)}
      onNext={() => onChange(page + 1)}
    >
      <span className="metrics-pagination-info">
        Page {page + 1} / {lastPage}
      </span>
    </Pagination>
  );
}
