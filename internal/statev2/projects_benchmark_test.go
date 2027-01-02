package statev2

import "testing"

// seedProjects fills only the tables projectsQuery and factProjectsQuery read.
// The shape follows a large real history: 40,000 sessions in 2,000 directories
// with 1.12M messages.
func seedProjects(b *testing.B, d *DB) {
	b.Helper()
	if err := d.RegisterInstance(b.Context(), Instance{ID: "first", OwnerID: "owner", Platform: "test", SourceKey: "fixture"}); err != nil {
		b.Fatal(err)
	}
	// The identity triggers only slow the seeding down.
	if _, err := d.db.Exec(`
		DROP TRIGGER analytics_fact_insert; DROP TRIGGER analytics_session_insert;
		CREATE TEMP TABLE n AS WITH RECURSIVE n(v) AS (SELECT 0 UNION ALL SELECT v+1 FROM n WHERE v<39999) SELECT v FROM n;
		INSERT INTO session(instance_id,id,title,directory,created_at,updated_at,source_deleted,revision,extensions,is_subagent)
			SELECT 'first',printf('ses_%032d',v),'A session title',printf('/home/user/src/project-%d',v%2000),v,v,0,1,'{}',v%3=0 FROM n;
		INSERT INTO analytics_fact SELECT 'first',printf('ses_%032d',n.v),printf('msg_%032d',n.v*28+m.v),(m.v/7)*3600000+m.v,
			CASE WHEN m.v%7=0 THEN 'user' ELSE 'assistant' END,'provider','model','build',0.1,10,5,0,0,0,0,0,0,0,0,0,'stop',0,1,1
			FROM n CROSS JOIN n m WHERE m.v<28;
		INSERT INTO analytics_session(instance_id,id,parent_id,directory,title,time_created,time_updated,project_id,source_deleted,user_messages,input_tokens,output_tokens,cost,is_subagent,messages)
			SELECT instance_id,id,parent_id,directory,title,created_at,updated_at,project_id,source_deleted,4,240,120,2.4,is_subagent,28 FROM session;`); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkProjects(b *testing.B) {
	d, err := Open(b.TempDir() + "/conversation.db")
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	seedProjects(b, d)
	b.Run("facts", func(b *testing.B) {
		for b.Loop() {
			rows, err := d.reader().QueryContext(b.Context(), factProjectsQuery, "owner")
			if err != nil {
				b.Fatal(err)
			}
			for rows.Next() {
			}
			if err := rows.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("summaries", func(b *testing.B) {
		for b.Loop() {
			if projects, err := d.Projects(b.Context(), "owner"); err != nil || len(projects) != 2000 {
				b.Fatal(len(projects), err)
			}
		}
	})
}
