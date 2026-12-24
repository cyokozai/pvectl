package diff

import "testing"

// TestComputeAgainstAbsentObject: an empty live config means the object
// does not exist yet. A rule that reads a missing key as a default
// ("onboot" absent means 0) must not invent a live value then: every
// key is an addition (#113).
func TestComputeAgainstAbsentObject(t *testing.T) {
	zeroWhenAbsent := func(cur, des string) (string, string, bool) {
		if cur == "" {
			cur = "0"
		}
		return cur, des, false
	}
	rules := Rules{"onboot": zeroWhenAbsent}

	t.Run("create shows the key only as an addition", func(t *testing.T) {
		res := Compute(map[string]any{}, map[string]any{"onboot": true, "cores": 1}, rules)
		if len(res.Entries) != 2 {
			t.Fatalf("Entries = %+v, want cores and onboot", res.Entries)
		}
		for _, e := range res.Entries {
			if e.Current != "" {
				t.Errorf("entry %+v must have empty Current on create", e)
			}
		}
	})

	t.Run("create still lists a value equal to the default", func(t *testing.T) {
		res := Compute(map[string]any{}, map[string]any{"onboot": false}, rules)
		if len(res.Entries) != 1 || res.Entries[0].Current != "" || res.Entries[0].Desired != "0" {
			t.Fatalf("Entries = %+v, want +onboot: 0", res.Entries)
		}
	})

	t.Run("existing object keeps the default for a missing key", func(t *testing.T) {
		live := map[string]any{"cores": 1}
		if res := Compute(live, map[string]any{"onboot": false}, rules); !res.Empty() {
			t.Errorf("onboot false over absent key: Entries = %+v, want empty", res.Entries)
		}
		res := Compute(live, map[string]any{"onboot": true}, rules)
		if len(res.Entries) != 1 || res.Entries[0].Current != "0" {
			t.Errorf("onboot true over absent key: Entries = %+v, want 0 -> 1", res.Entries)
		}
	})
}
