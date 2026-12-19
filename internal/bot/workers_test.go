package bot

import (
	"testing"

	"go.uber.org/zap"
)

func TestGetNextWorkerRoundRobinAndEmpty(t *testing.T) {
	old := Workers
	defer func() { Workers = old }()

	Workers = &BotWorkers{log: zap.NewNop()}
	if GetNextWorker() != nil {
		t.Fatal("empty worker list must return nil")
	}

	Workers = &BotWorkers{
		log: zap.NewNop(),
		Bots: []*Worker{
			{ID: 1},
			{ID: 2},
		},
	}
	for i, want := range []int{1, 2, 1, 2} {
		worker := GetNextWorker()
		if worker == nil || worker.ID != want {
			t.Fatalf("pick %d = %+v, want ID %d", i, worker, want)
		}
	}
}
