package session

import "testing"

func TestProcessTreeSubtreeCPU(t *testing.T) {
	// Tree:
	//   10 -> 20, 30
	//   20 -> 40
	// CPU: 10=1.0, 20=2.0, 30=0.5, 40=5.0
	tree := NewProcessTree([]Proc{
		{PID: 10, PPID: 1, CPU: 1.0},
		{PID: 20, PPID: 10, CPU: 2.0},
		{PID: 30, PPID: 10, CPU: 0.5},
		{PID: 40, PPID: 20, CPU: 5.0},
	})

	tests := []struct {
		name string
		pid  int
		want float64
	}{
		{"full subtree", 10, 8.5},
		{"partial subtree", 20, 7.0},
		{"leaf process", 40, 5.0},
		{"childless node", 30, 0.5},
		{"unknown pid", 999, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tree.SubtreeCPU(tt.pid)
			if got != tt.want {
				t.Errorf("SubtreeCPU(%d) = %v, want %v", tt.pid, got, tt.want)
			}
		})
	}
}

func TestProcessTreeSubtreeCPUHandlesCycles(t *testing.T) {
	// Defensive: a malformed tree with a cycle must not infinite-loop.
	tree := NewProcessTree([]Proc{
		{PID: 10, PPID: 20, CPU: 1.0}, // cycle back to 10
		{PID: 20, PPID: 10, CPU: 2.0},
	})

	got := tree.SubtreeCPU(10)
	if got != 3.0 {
		t.Errorf("SubtreeCPU(10) with cycle = %v, want 3.0", got)
	}
}
