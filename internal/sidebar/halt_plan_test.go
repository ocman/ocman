package sidebar

// Preserve the old seed as an independent oracle for canonical/legacy keys,
// cycles, parent propagation, retained sources and publication boundaries.
const catalogueHaltCTE = `, halted(id,parent_id,at,owner_id,platform,source_key) AS (
 SELECT c.id,c.parent_native_id,h.updated_at,c.owner_id,c.platform,c.source_key FROM core.session_catalog c
 JOIN runtime r ON r.owner=c.owner_id AND r.platform=c.platform AND r.source=c.source_key
 JOIN core.setting h ON h.key='session.halt.latest.'||c.id OR (c.legacy_keys=1 AND h.key='session.halt.latest.'||c.native_id)
 WHERE c.creation_state='ready' AND c.purged=0
 UNION SELECT c.id,c.parent_native_id,h.at,c.owner_id,c.platform,c.source_key FROM halted h
 JOIN core.session_catalog c ON c.native_id=h.parent_id AND c.native_id<>'' AND c.owner_id=h.owner_id AND c.platform=h.platform AND c.source_key=h.source_key
 WHERE c.creation_state='ready' AND c.purged=0
 ), halt_flags AS (SELECT id,max(at) AS at FROM halted GROUP BY id)`
