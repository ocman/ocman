package state

import (
	"fmt"
	"testing"
)

// BenchmarkSessionOverlayReads compares the session-list overlay reads on a
// live-shaped disposable fixture: 20,000 retained routine runs and 20,000
// factory attempts, 10,000 distinct linked sessions (two runs/attempts each,
// a tenth of the runs in excluded "existing" mode), and a 50-row page whose
// identities the bounded read probes.
func BenchmarkSessionOverlayReads(b *testing.B) {
	d := openTestStateDB(b)
	if _, err := d.db.Exec(`INSERT INTO routine (id,name,prompt,directory,remote_id,schedule_kind,schedule_config_json,enabled,created_at,updated_at)
		VALUES('rt','bench','p','/d','local','none','{}',1,1,1)`); err != nil {
		b.Fatal(err)
	}
	if _, err := d.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<20000)
		INSERT INTO routine_run (id,routine_id,routine_updated_at,routine_name,prompt,directory,remote_id,trigger,state,occurrence_at,created_at,platform,session_id,session_mode)
		SELECT 'run-'||printf('%06d',x),'rt',1,'n','p','/d','local','manual','success',x,x,
			CASE x%2 WHEN 0 THEN 'opencode' ELSE 'claude' END,
			CASE WHEN x%10=0 THEN '' ELSE 'session-'||(x%10000) END,
			CASE x%20 WHEN 1 THEN 'existing' ELSE 'new' END
		FROM n`); err != nil {
		b.Fatal(err)
	}
	if _, err := d.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<20000)
		INSERT INTO factory_attempt (id,epic_id,work_item_id,sequence,phase,session_platform,session_id,frozen_policy_json,created_at,updated_at)
		SELECT 'at-'||printf('%06d',x),'ep','w-'||x,1,'active',
			CASE x%3 WHEN 0 THEN '' WHEN 1 THEN 'opencode' ELSE 'claude' END,
			CASE x%3 WHEN 0 THEN '' ELSE 'session-'||(x%10000) END,
			'{}',x,1
		FROM n`); err != nil {
		b.Fatal(err)
	}
	page := make([]Key, 0, 50)
	for i := 0; i < 50; i++ {
		platform := "opencode"
		if i%2 == 1 {
			platform = "claude"
		}
		page = append(page, Key{Platform: platform, SessionID: fmt.Sprintf("session-%d", 100+i)})
	}
	// Skewed history: one reused session with a month of five-minute runs
	// (8,640) and one Factory session with half that many attempts, so the
	// per-identity winner seek is measured against deep history, not only
	// against the flat fixture.
	if _, err := d.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<8640)
		INSERT INTO routine_run (id,routine_id,routine_updated_at,routine_name,prompt,directory,remote_id,trigger,state,occurrence_at,created_at,platform,session_id,session_mode)
		SELECT 'hot-'||printf('%06d',x),'rt',1,'n','p','/d','local','schedule','success',1000000+x,1000000+x,'opencode','hot','reuse'
		FROM n;
		WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<4320)
		INSERT INTO factory_attempt (id,epic_id,work_item_id,sequence,phase,session_platform,session_id,frozen_policy_json,created_at,updated_at)
		SELECT 'hot-at-'||printf('%06d',x),'ep','hot-w-'||x,1,'active','opencode','hot','{}',1000000+x,1
		FROM n`); err != nil {
		b.Fatal(err)
	}
	skewed := append(append([]Key{}, page[:49]...), Key{Platform: "opencode", SessionID: "hot"})
	cases := []struct {
		name string
		read func() (int, error)
	}{
		{"routine-full", func() (int, error) { m, err := d.RoutineSessions(b.Context()); return len(m), err }},
		{"routine-page50", func() (int, error) { m, err := d.RoutineSessionsFor(b.Context(), page); return len(m), err }},
		{"routine-page50-skewed", func() (int, error) { m, err := d.RoutineSessionsFor(b.Context(), skewed); return len(m), err }},
		{"factory-full", func() (int, error) { m, err := d.FactorySessions(b.Context()); return len(m), err }},
		{"factory-page50", func() (int, error) { m, err := d.FactorySessionsFor(b.Context(), page); return len(m), err }},
		{"factory-page50-skewed", func() (int, error) { m, err := d.FactorySessionsFor(b.Context(), skewed); return len(m), err }},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				got, err := tc.read()
				if err != nil {
					b.Fatal(err)
				}
				if got == 0 {
					b.Fatal("overlay returned nothing")
				}
			}
		})
	}
}
