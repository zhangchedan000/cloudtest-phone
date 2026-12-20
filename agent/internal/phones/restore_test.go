package phones

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreV2(t *testing.T) {
	s, _, _ := newTestService(t, true, "software")
	id := "123456789abc"
	old := s.dataDir(id)
	if e := os.MkdirAll(old, 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(old, "keep")
	if e := os.WriteFile(file, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	digest, e := payloadHash(file)
	if e != nil {
		t.Fatal(e)
	}
	if verifyBackup(file, Backup{PayloadSHA: digest}) != nil || verifyBackup(file, Backup{PayloadSHA: "wrong"}) == nil || verifyBackup(file, Backup{Format: 2}) == nil {
		t.Fatal("digest")
	}
	if s.swapRestore(id, filepath.Join(s.phoneDir(id), "missing"), old) == nil {
		t.Fatal("unexpected restore")
	}
	if data, e := os.ReadFile(file); e != nil || string(data) != "old" {
		t.Fatal("lost original")
	}
	if e = s.checkRestoreJournal(id); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(s.phoneDir(id), ".restore-pending"), []byte("interrupted"), 0600); e != nil {
		t.Fatal(e)
	}
	if s.checkRestoreJournal(id) == nil {
		t.Fatal("ignored interruption")
	}
}

func TestDataJobMaintenanceGate(t *testing.T) {
	s, _, _ := newTestService(t, true, "software")
	s.maintenance.RLock()
	if s.BeginMaintenance() {
		t.Fatal("backup overlap")
	}
	s.maintenance.RUnlock()
	if !s.BeginMaintenance() {
		t.Fatal("idle")
	}
	if !s.Busy() || s.BeginMaintenance() || s.maintenance.TryRLock() {
		t.Fatal("not exclusive")
	}
	s.EndMaintenance()
	if !s.maintenance.TryRLock() {
		t.Fatal("leaked")
	}
	s.maintenance.RUnlock()
}

func TestStoreOnlyCreate(t *testing.T) {
	for _, v := range []int{15, 16} {
		s, _, _ := newTestService(t, true, "software")
		s.cfg.Images = nil
		s.cfg.GappsImages = map[int]string{v: "store"}
		req := CreateRequest{Name: "Fixture", ModelID: "poco-x4-gt", AndroidVersion: v, ProxyID: DirectDevProxyID}
		if _, err := s.Create(req); err == nil {
			t.Fatal("missing image accepted")
		}
		req.Gapps = true
		if _, err := s.Create(req); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInsufficientRestoreSpace(t *testing.T) {
	if checkSpace(t.TempDir(), 1<<60) == nil {
		t.Fatal("ignored capacity")
	}
}

func TestRejectUnsafeTransitionsBeforeDataMove(t *testing.T) {
	for _, v := range []int{15, 16} {
		for _, scenario := range []string{"pending", "blocked", "minimum"} {
			if scenario == "minimum" && v == 15 {
				continue
			}
			s, _, st := newTestService(t, true, "software")
			s.cfg.GappsImages = map[int]string{15: "store15", 16: "store16"}
			req := CreateRequest{Name: "Fixture", ModelID: "poco-x4-gt", AndroidVersion: v, ProxyID: DirectDevProxyID, Gapps: true}
			p, err := s.Create(req)
			if err != nil {
				t.Fatal(err)
			}
			m := s.model(p.ModelID)
			if err = os.MkdirAll(s.dataDir(p.ID), 0700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(s.dataDir(p.ID), "keep")
			if err = os.WriteFile(file, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			switch scenario {
			case "minimum":
				m.AndroidVersions = []int{16}
				req.AndroidVersion = 15
			case "blocked":
				m.Validation = &StoreValidation{Blocked: []string{"fixture"}}
			case "pending":
				if err = os.WriteFile(filepath.Join(s.phoneDir(p.ID), ".restore-pending"), []byte("pending"), 0600); err != nil {
					t.Fatal(err)
				}
				if s.Delete(ctx, p.ID) == nil || s.StartBackup(p.ID, "") == nil {
					t.Fatal("interrupted restore must block delete and backup")
				}
			}
			if scenario != "minimum" && s.Save(p.ID, SaveRequest{ModelID: &p.ModelID}) == nil {
				t.Fatal("unsafe save")
			}
			if scenario != "pending" {
				if _, err = s.Create(req); err == nil {
					t.Fatal("unsafe create")
				}
			}
			if s.Reset(ctx, p.ID, ResetRequest{AndroidVersion: req.AndroidVersion}) == nil {
				t.Fatalf("%d %s reset succeeded", v, scenario)
			}
			snap := st.Snapshot()
			q, err := snap.Phone(p.ID)
			data, fileErr := os.ReadFile(file)
			entries, _ := os.ReadDir(s.trashDir())
			if err != nil || q.AndroidVersion != v || fileErr != nil || string(data) != "old" || len(entries) != 0 {
				t.Fatal("state changed on rejection")
			}
		}
	}
}
