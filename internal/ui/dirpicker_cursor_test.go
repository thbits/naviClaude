package ui

import "testing"

// A folder picked with the arrows or a click stays picked when a late walk
// ranks others above it, so Enter opens the one on screen.
func TestDirPickerKeepsAChosenFolderWhenALateWalkLands(t *testing.T) {
	const chosen = "/proj/api-tools"
	choose := map[string]func(*DirPickerModel){
		"arrow": func(m *DirPickerModel) { m.MoveDown() },
		"click": func(m *DirPickerModel) { m.SetCursor(1) },
	}
	for name, pick := range choose {
		t.Run(name, func(t *testing.T) {
			m := NewDirPicker()
			m.Show("/proj", nil)
			m, _ = m.Update(dirCandidatesMsg{base: "/proj", subdirs: []string{"/proj/api-one", chosen}})
			typeQuery(&m, "api")
			pick(&m)
			if got := m.Selected(); got != chosen {
				t.Fatalf("precondition: Selected() = %q, want %q", got, chosen)
			}
			m, _ = m.Update(dirWalkMsg{base: "/proj", dirs: []string{"/proj/x/api", "/proj/y/api"}})
			if got := m.Selected(); got != chosen {
				t.Errorf("after the base walk Selected() = %q, want %q", got, chosen)
			}
			m, _ = m.Update(dirHomeWalkMsg{showID: m.showID, dirs: []string{"/api"}})
			if got := m.Selected(); got != chosen {
				t.Errorf("after the home walk Selected() = %q, want %q", got, chosen)
			}

			// A new query is a new search: the best match is picked again.
			typeQuery(&m, "apis")
			typeQuery(&m, "api")
			if m.Cursor() != 0 {
				t.Errorf("after retyping the cursor is on row %d, want the best match", m.Cursor())
			}
			m, _ = m.Update(dirWalkMsg{base: "/proj", dirs: []string{"/proj/x/api", "/proj/y/api"}})
			if m.Cursor() != 0 {
				t.Errorf("an untouched cursor moved to row %d", m.Cursor())
			}
		})
	}
}
