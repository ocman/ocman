import { useId, useMemo, useState } from 'react';
import { Button, ButtonGroup } from '../components/Control';
import { DataTable } from '../components/DataTable';
import { formatFullDateTime } from '../lib/format';
import type { SubscriptionHistorySeries } from '../lib/subscriptionHistorySeries';

const ROWS_PER_PAGE = 25;

type DataSeries = Pick<SubscriptionHistorySeries, 'key' | 'label' | 'data'>;

function ChartDataTable({ name, seriesHeading, series, min, max }: {
  name: string;
  seriesHeading: string;
  series: DataSeries[];
  min: number;
  max: number;
}) {
  const [page, setPage] = useState(0);
  const rows = useMemo(() => series.flatMap(({ key, label, data }) => data
    .filter(({ x, lineBreak }) => !lineBreak && x >= min && x <= max)
    .map(({ x, y }) => ({ key, label, x, y })))
    .sort((a, b) => b.x - a.x), [series, min, max]);
  if (!rows.length) return <p>No readings in this period.</p>;

  const lastPage = Math.ceil(rows.length / ROWS_PER_PAGE) - 1;
  const currentPage = Math.min(page, lastPage);
  const start = currentPage * ROWS_PER_PAGE;
  const end = Math.min(start + ROWS_PER_PAGE, rows.length);
  return <>
    {lastPage > 0 && <ButtonGroup className="subscription-history-pagination" label="Chart data pages">
      <Button type="button" size="small" aria-disabled={currentPage === 0}
        onClick={() => { if (currentPage > 0) setPage(currentPage - 1); }}>Newer readings</Button>
      <Button type="button" size="small" aria-disabled={currentPage === lastPage}
        onClick={() => { if (currentPage < lastPage) setPage(currentPage + 1); }}>Older readings</Button>
      <span role="status">Rows {start + 1}–{end} of {rows.length}</span>
    </ButtonGroup>}
    <DataTable className="subscription-history-table" framed aria-label={`${name} data`}>
      <thead><tr><th scope="col">Timestamp</th><th scope="col">{seriesHeading}</th><th scope="col">Used</th></tr></thead>
      <tbody>{rows.slice(start, end).map(({ key, label, x, y }) => <tr key={`${key}:${x}`}>
        <td><time dateTime={new Date(x).toISOString()}>{formatFullDateTime(x)}</time></td>
        <td>{label}</td>
        <td>{y === null ? 'No reading' : `${y}%`}</td>
      </tr>)}</tbody>
    </DataTable>
  </>;
}

/** The recorded readings behind a chart, mounted only while expanded. */
export function SubscriptionChartData({ name, seriesHeading = 'Quota window or budget', series, days, min, max }: {
  name: string;
  seriesHeading?: string;
  series: DataSeries[];
  days: number;
  min: number;
  max: number;
}) {
  const [open, setOpen] = useState(false);
  const dataId = useId();
  return <div className="subscription-chart-data">
    <Button type="button" size="small" aria-expanded={open} aria-controls={dataId}
      onClick={() => setOpen(value => !value)}>View chart data</Button>
    <div id={dataId} className="subscription-history-data" hidden={!open}>
      {open && <ChartDataTable key={days} name={name} seriesHeading={seriesHeading} series={series} min={min} max={max} />}
    </div>
  </div>;
}
