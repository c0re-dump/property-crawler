package store

import (
	"strings"
	"testing"
)

func TestFindMatch(t *testing.T) {
	desc := "Тиха ул. без трафик.\nНа метри от бул.\nВИТОША, " + strings.Repeat("а", 80)
	m := findMatch(desc, "бул. витоша")
	if m == nil || m.Hit != "бул. ВИТОША" || !strings.HasSuffix(m.Before, "На метри от ") || !strings.HasSuffix(m.After, "…") {
		t.Errorf("phrase: %+v", m)
	}
	if m = findMatch(desc, "ул. витоша пазар"); m == nil || m.Hit != "ВИТОША" {
		t.Errorf("longest word first: %+v", m)
	}
	if m = findMatch(desc, "Пиротска"); m != nil {
		t.Errorf("no match expected: %+v", m)
	}
}
