package store

import "testing"

// Version 15: waits move to minutes. Ticked titles become 5 minutes, once;
// the rest keep their length.
func TestWaitsMoveToMinutesOnce(t *testing.T) {
	st := openTest(t)
	db := st.DB
	db.Exec(`INSERT INTO autodelete_rules(instance,arr_id,users,enabled,grace_hours,updated_at) VALUES('radarr',1,'["a"]',1,1,1),('radarr',2,'["a"]',0,3,1)`)
	db.Exec(`PRAGMA user_version = 14`)
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	got := map[int]int{}
	rows, _ := db.Query(`SELECT arr_id, grace_minutes FROM autodelete_rules`)
	for rows.Next() {
		var id, m int
		rows.Scan(&id, &m)
		got[id] = m
	}
	rows.Close()
	if got[1] != 5 || got[2] != 180 {
		t.Fatalf("after the move: %v", got)
	}
	db.Exec(`UPDATE autodelete_rules SET grace_minutes=30 WHERE arr_id=1`)
	db.Exec(`PRAGMA user_version = 15`)
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	var m int
	db.QueryRow(`SELECT grace_minutes FROM autodelete_rules WHERE arr_id=1`).Scan(&m)
	if m != 30 {
		t.Fatalf("the one-time change ran again: %d", m)
	}
}
