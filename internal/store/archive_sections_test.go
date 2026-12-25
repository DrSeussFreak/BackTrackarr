package store

import (
	"context"
	"testing"
)

// Something Plex handed over without a library isn't a library: once it is
// gone it no longer shows as one with no name.
func TestArchiveSummaryLeavesOutNoLibrary(t *testing.T) {
	st := openTest(t)
	for _, q := range []string{
		`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,seen_at) VALUES('s','1','2','Movies','movie','Heat',1)`,
		`INSERT INTO plex_items(server_id,rating_key,type,title,seen_at,deleted_at) VALUES('s','2','movie','Clip',1,2)`,
	} {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := st.ArchiveSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Sections) != 1 || sum.Sections[0].SectionID != "2" {
		t.Errorf("got %d sections: %+v", len(sum.Sections), sum.Sections)
	}
}
