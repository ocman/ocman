package analyticsdata

// HourAggregates summarizes analytics_fact rows into one analytics_hour row.
// statev2 fills the hourly table with it, and db folds the exact boundary facts
// of a window into the same shape. The extra outcome, timing and
// priced/unpriced splits let dashboard readers rebuild every request-level
// total without loading facts. Effective cost is reported cost when positive,
// otherwise linear token pricing of the unpriced token sums. Column order
// matches analytics_hour, and db scans it by position.
const HourAggregates = `min(time_created),max(time_created),count(*),
	sum(input_tokens),sum(output_tokens),sum(cache_read),sum(cache_write),sum(cost),
	sum(is_completed),sum(is_error),sum(is_completed AND NOT is_error),
	sum(duration_ms),sum(duration_ms>0),sum(agent_ms),sum(tool_ms),sum(unknown_ms),
	sum(CASE WHEN tokens_per_second>0 THEN tokens_per_second ELSE 0 END),sum(tokens_per_second>0),
	sum(CASE WHEN cache_read+cache_write>0 THEN cache_read*1.0/(cache_read+cache_write) ELSE 0 END),
	sum(CASE WHEN cost>0 THEN cost ELSE 0 END),
	sum(CASE WHEN cost>0 THEN 0 ELSE input_tokens END),sum(CASE WHEN cost>0 THEN 0 ELSE output_tokens END),
	sum(CASE WHEN cost>0 THEN 0 ELSE cache_read END),sum(CASE WHEN cost>0 THEN 0 ELSE cache_write END)`
