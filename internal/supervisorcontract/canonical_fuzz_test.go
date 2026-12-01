package supervisorcontract

import "testing"

func FuzzCanonicalSpawnSpecDeterministic(f *testing.F) {
	f.Add("alpha", "beta", "value")
	f.Add("--model", "/models/a.gguf", "test")
	f.Fuzz(func(t *testing.T, first, second, environmentValue string) {
		spec := spawnFixture()
		spec.ArgumentVector = []string{first, second}
		spec.Environment = map[string]string{"LARM_MODE": environmentValue}
		left, leftErr := CanonicalSpawnSpec(spec)
		right, rightErr := CanonicalSpawnSpec(spec)
		if (leftErr == nil) != (rightErr == nil) {
			t.Fatalf("canonicalization error is not deterministic")
		}
		if leftErr == nil && string(left) != string(right) {
			t.Fatalf("canonical representation is not deterministic")
		}
	})
}
