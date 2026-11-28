package RouteGlobals

import (
	"sync"
	"testing"
)

// These tests are meant to be run with the race detector:
//
//	go test -race ./RouteGlobals

func reset_sched_gen_queue() {
	rw_queue_mutex.Lock()
	defer rw_queue_mutex.Unlock()
	departments_schedule_generation_queue = make([]DeptSchedGenKey, 0)
}

func pop_sched_gen_key(t *testing.T) (DeptSchedGenKey, bool) {
	t.Helper()

	department_to_encode, semester, err := PopDepartmentToEncodeFromSchedGenQueue()
	if err != nil {
		return DeptSchedGenKey{}, false
	}

	if len(department_to_encode) != 1 {
		t.Fatalf("expected exactly one department per pop, got %d", len(department_to_encode))
	}

	for department_id := range department_to_encode {
		return DeptSchedGenKey{DepartmentID: department_id, Semester: semester}, true
	}

	return DeptSchedGenKey{}, false
}

func TestIsSchedGenQueueEmpty(t *testing.T) {
	rw_queue_mutex.Lock()
	departments_schedule_generation_queue = nil
	rw_queue_mutex.Unlock()

	if !IsSchedGenQueueEmpty() {
		t.Fatal("a nil queue should be empty")
	}

	reset_sched_gen_queue()

	if !IsSchedGenQueueEmpty() {
		t.Fatal("a new queue should be empty")
	}

	PushNewDeptToDeptSchedGenQueue(DeptSchedGenKey{DepartmentID: 1, Semester: 0})

	if IsSchedGenQueueEmpty() {
		t.Fatal("queue with one item should not be empty")
	}

	if _, ok := pop_sched_gen_key(t); !ok {
		t.Fatal("expected to pop the pushed item")
	}

	if !IsSchedGenQueueEmpty() {
		t.Fatal("queue should be empty after popping its only item")
	}
}

// Many requests for overlapping departments arrive at once. Each department and semester
// must be accepted exactly once, and the queue must hold each of them exactly once.
func TestSchedGenQueueConcurrentPushDeduplicates(t *testing.T) {
	reset_sched_gen_queue()
	t.Cleanup(reset_sched_gen_queue)

	const pushers = 8
	const departments = 50

	// Each pusher records its own accepted keys and they're merged after wg.Wait().
	// Sharing a lock-protected counter between pushers would order their pushes and
	// could hide a data race inside PushNewDeptToDeptSchedGenQueue from the race detector.
	accepted_by_pusher := make([][]DeptSchedGenKey, pushers)
	var wg sync.WaitGroup

	for pusher := range pushers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for department_id := 1; department_id <= departments; department_id++ {
				for semester := range 3 {
					key := DeptSchedGenKey{DepartmentID: uint16(department_id), Semester: semester}
					if PushNewDeptToDeptSchedGenQueue(key) {
						accepted_by_pusher[pusher] = append(accepted_by_pusher[pusher], key)
					}
				}
			}
		}()
	}

	wg.Wait()

	accepted := make(map[DeptSchedGenKey]int)
	for _, keys := range accepted_by_pusher {
		for _, key := range keys {
			accepted[key]++
		}
	}

	expected := departments * 3
	seen := make(map[DeptSchedGenKey]bool)

	for {
		key, ok := pop_sched_gen_key(t)
		if !ok {
			break
		}
		if seen[key] {
			t.Fatalf("%+v was queued more than once", key)
		}
		seen[key] = true
	}

	if len(seen) != expected {
		t.Fatalf("expected %d queued items, got %d", expected, len(seen))
	}

	if len(accepted) != expected {
		t.Fatalf("expected %d accepted pushes, got %d", expected, len(accepted))
	}

	for key, count := range accepted {
		if count != 1 {
			t.Errorf("%+v was accepted %d times, expected once", key, count)
		}
	}
}

// Pushes and pops run at the same time, like generate requests arriving while the
// worker drains the queue. Every pushed item must be popped exactly once.
func TestSchedGenQueueConcurrentPushAndPop(t *testing.T) {
	reset_sched_gen_queue()
	t.Cleanup(reset_sched_gen_queue)

	const pushers = 4
	const per_pusher = 100
	const expected = pushers * per_pusher

	var wg sync.WaitGroup

	for pusher := range pushers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range per_pusher {
				// distinct key per item: pusher in the semester, item in the department id
				PushNewDeptToDeptSchedGenQueue(DeptSchedGenKey{DepartmentID: uint16(i + 1), Semester: pusher})
			}
		}()
	}

	pushes_done := make(chan struct{})
	go func() {
		wg.Wait()
		close(pushes_done)
	}()

	seen := make(map[DeptSchedGenKey]bool)

	for len(seen) < expected {
		key, ok := pop_sched_gen_key(t)
		if !ok {
			select {
			case <-pushes_done:
				if IsSchedGenQueueEmpty() {
					t.Fatalf("queue drained after %d of %d items", len(seen), expected)
				}
			default:
			}
			continue
		}
		if seen[key] {
			t.Fatalf("%+v was popped more than once", key)
		}
		seen[key] = true
	}

	if !IsSchedGenQueueEmpty() {
		t.Fatal("queue should be empty after every item was popped")
	}
}
