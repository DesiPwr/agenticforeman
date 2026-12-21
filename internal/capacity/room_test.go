package capacity

import (
	"context"
	"errors"
	"testing"
)

// placement weighs the conductor by its own figures, read as its
// capacity checks read them, so a roomy conductor is not scored as empty.
func TestRoomIsTheMachinesFiguresNow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name string
		gate *Gate
		want Room
	}{
		{"every figure read", &Gate{
			Machine: fakeMachine{m: Machine{FreeMemory: 12 << 30, CPUIdle: 60}},
			Docker:  fakeDocker{m: DockerMemory{Total: 8 << 30, Used: 3 << 30}},
			Usage:   fakeUsage{current: 0.3},
		}, Room{FreeMemoryMB: 12 << 10, DockerRoomMB: 5 << 10, CPUIdle: 60, Usage: 0.3}},
		{"no Docker, no usage", &Gate{Machine: fakeMachine{m: Machine{FreeMemory: 4 << 30, CPUIdle: Unknown}}},
			Room{FreeMemoryMB: 4 << 10, CPUIdle: Unknown}},
		{"a machine that cannot be read", &Gate{Machine: fakeMachine{err: errors.New("no vm_stat")},
			Docker: fakeDocker{err: errors.New("no docker")}}, Room{CPUIdle: Unknown}},
		{"Docker over its limit has no room", &Gate{Machine: fakeMachine{m: Machine{FreeMemory: 1 << 30}},
			Docker: fakeDocker{m: DockerMemory{Total: 2 << 30, Used: 3 << 30}}}, Room{FreeMemoryMB: 1 << 10}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.gate.Room(ctx); got != tt.want {
				t.Errorf("Room = %+v; want %+v", got, tt.want)
			}
		})
	}
}
