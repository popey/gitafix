package issues

import "testing"

func TestBeginnerScore(t *testing.T) {
	aliases := map[string]string{"new-here": "good first issue", "NEW_HERE": "beginner", "easy": "help wanted"}
	for tag, want := range map[string]int{
		"good first issue": 3, "GOOD_first--issue": 3, "first-timers-only": 3, " New    Here ": 3,
		"difficulty: beginner": 2, "Starter": 2, "help-wanted": 1, "easy": 1, "not easy": 0, "uneasy": 0,
	} {
		if got := beginnerScore([]string{tag}, aliases); got != want {
			t.Errorf("%q score %d, want %d", tag, got, want)
		}
	}
	if score := beginnerScore([]string{"beginner", "new here", "easy"}, aliases); score != 3 {
		t.Errorf("highest score = %d", score)
	}
	if score := beginnerScore([]string{"new-here"}, nil); score != 0 {
		t.Errorf("source alias leaked, score %d", score)
	}
}

func TestSameLabels(t *testing.T) {
	tags := []string{"help wanted", "First steps"}
	if !SameLabels(tags, []string{"first-steps", "HELP_WANTED", "help wanted"}) {
		t.Fatal("order, repetition and spelling should not change the label set")
	}
	if SameLabels(tags, []string{"help wanted", "beginner"}) {
		t.Fatal("changed labels must not compare equal")
	}
}
