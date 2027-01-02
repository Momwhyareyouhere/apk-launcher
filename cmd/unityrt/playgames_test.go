package main

import "testing"

func TestTaskTells(t *testing.T) {
	for _, c := range []struct {
		iface  string
		failed bool
		want   bool
	}{
		{"OnSuccessListener", false, true}, {"OnSuccessListener", true, false},
		{"OnFailureListener", true, true}, {"OnFailureListener", false, false},
		{"OnCompleteListener", true, true}, {"OnCompleteListener", false, true},
		{"OnCanceledListener", true, false},
	} {
		if got := taskTells(c.iface, c.failed); got != c.want {
			t.Errorf("taskTells(%s, %v) = %v", c.iface, c.failed, got)
		}
	}
}
