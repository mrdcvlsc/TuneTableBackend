package RoutesV1_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mrdcvlsc/TuneTableBackend/GeneticAlgorithm"
	"github.com/mrdcvlsc/TuneTableBackend/RouteGlobals"
	"github.com/mrdcvlsc/TuneTableBackend/Routes/RoutesV1"
	"github.com/mrdcvlsc/TuneTableBackend/Schedule"
	"github.com/mrdcvlsc/TuneTableBackend/StorageResources"
	"github.com/mrdcvlsc/TuneTableBackend/StorageSchedule"
	"github.com/mrdcvlsc/TuneTableBackend/Tests/MemoryPersistence"
)

// These tests run schedule generation end to end (HTTP request, queue, worker goroutine,
// genetic algorithm) against in-memory storage. Before the fixes for the process-crash
// bugs V1 and V2, a panic in the worker goroutine ended the whole test binary.

const test_semester = 0

var test_request_key = RouteGlobals.DeptSchedGenKey{DepartmentID: MemoryPersistence.DepartmentID, Semester: test_semester}

// wires the generation route to in-memory storage, the way main.go wires it to JSON files or MongoDB.
func setup_generation_router(t *testing.T, resources *MemoryPersistence.ResourceReader, schedules *MemoryPersistence.ScheduleStore) *gin.Engine {
	t.Helper()

	t.Setenv("AUTH", "") // login checks off, whatever the developer's environment says

	RouteGlobals.ResourcesPersistence = &StorageResources.Persistence{ReaderService: resources}
	RouteGlobals.SchedulePersistence = &StorageSchedule.Persistence{LoadService: schedules, SaveService: schedules}

	RouteGlobals.InitializeCachedUniversitySchedule()
	RouteGlobals.InitDeptSchedGenQueue()
	RouteGlobals.ClearCachedUniversitySchedule()
	t.Cleanup(RouteGlobals.ClearCachedUniversitySchedule)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/v1/generate_schedule", RoutesV1.RequestGenerateSchedule)

	return router
}

// posts a generation request for the fixture department and waits until the worker has drained the queue.
func request_generation_and_wait(t *testing.T, router *gin.Engine) RouteGlobals.SchedGenResult {
	t.Helper()

	request := httptest.NewRequest(http.MethodPost, "/v1/generate_schedule?department_id=1&semester=0", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusAccepted {
		t.Fatalf("POST generate_schedule: status %d, body %q", response.Code, response.Body.String())
	}

	deadline := time.Now().Add(2 * time.Minute)

	for RouteGlobals.IsGeneratingSchedule.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the generation worker did not finish within 2 minutes")
		}

		time.Sleep(10 * time.Millisecond)
	}

	return RouteGlobals.GetDepartSchedGenResult(test_request_key)
}

// a stored schedule with one clash-free class per stored timetable, `sections` timetables long.
func stored_schedule_with_classes(sections int) Schedule.UniTimeTables {
	university_schedule := make(Schedule.UniTimeTables, sections)

	for usi := 0; usi < sections && usi < MemoryPersistence.SmallUniversitySections; usi++ {
		instructor_and_room := uint16(usi + 1)
		MemoryPersistence.PlaceBlock(&university_schedule[usi], usi, 0, 2, MemoryPersistence.SubjectID, instructor_and_room, instructor_and_room)
	}

	return university_schedule
}

func assert_failed_with(t *testing.T, result RouteGlobals.SchedGenResult, message_part string) {
	t.Helper()

	if result.Status != RouteGlobals.SchedGenStatusInternalError {
		t.Fatalf("status = %q, want %q (message: %q)", result.Status, RouteGlobals.SchedGenStatusInternalError, result.Message)
	}

	if !strings.Contains(strings.ToLower(result.Message), strings.ToLower(message_part)) {
		t.Fatalf("message %q does not mention %q", result.Message, message_part)
	}
}

func assert_stored_unchanged(t *testing.T, schedules *MemoryPersistence.ScheduleStore, want Schedule.UniTimeTables) {
	t.Helper()

	stored, _ := schedules.Stored(test_semester)

	if !reflect.DeepEqual(stored, want) {
		t.Fatal("the stored schedule was modified by a generation that should not have run")
	}
}

// V1: a clash in the stored schedule made encode_schedule format its error message with
// a nil error, and the resulting panic ended the process.
func TestGenerateScheduleWithClashingStoredScheduleFailsTheRequest(t *testing.T) {
	resources := MemoryPersistence.SmallUniversity()
	schedules := MemoryPersistence.NewScheduleStore()

	// both sections take the subject on Monday 07:00 with the same instructor in the same room
	clashing := make(Schedule.UniTimeTables, MemoryPersistence.SmallUniversitySections)

	for usi := range clashing {
		MemoryPersistence.PlaceBlock(&clashing[usi], 0, 0, 2, MemoryPersistence.SubjectID, 1, 1)
	}

	schedules.SaveSchedules(clashing, test_semester)

	result := request_generation_and_wait(t, setup_generation_router(t, resources, schedules))

	assert_failed_with(t, result, "vertically overlapping")
	assert_stored_unchanged(t, schedules, clashing)
}

// V2: a stored schedule that does not line up with the curricula reached the genetic
// algorithm, which panicked in its mutation step (longer schedule) or while indexing
// past the end of the schedule (shorter schedule).
func TestGenerateScheduleWithWrongSectionCountFailsTheRequest(t *testing.T) {
	cases := []struct {
		name     string
		sections int
	}{
		{"longer than the curricula", MemoryPersistence.SmallUniversitySections + 1},
		{"shorter than the curricula", MemoryPersistence.SmallUniversitySections - 1},
	}

	for _, test_case := range cases {
		t.Run(test_case.name, func(t *testing.T) {
			resources := MemoryPersistence.SmallUniversity()
			schedules := MemoryPersistence.NewScheduleStore()

			stored := stored_schedule_with_classes(test_case.sections)
			schedules.SaveSchedules(stored, test_semester)

			result := request_generation_and_wait(t, setup_generation_router(t, resources, schedules))

			assert_failed_with(t, result, "indexing error")
			assert_stored_unchanged(t, schedules, stored)
		})
	}
}

// Any other panic inside the worker must fail the request it happened in, not the process,
// and leave the worker able to run later requests.
func TestGenerateScheduleWorkerSurvivesPanics(t *testing.T) {
	cases := []struct {
		name   string
		inject func(*MemoryPersistence.ResourceReader, *MemoryPersistence.ScheduleStore)
	}{
		{"while processing a request", func(_ *MemoryPersistence.ResourceReader, schedules *MemoryPersistence.ScheduleStore) {
			schedules.PanicOnLoad = "simulated storage panic"
		}},
		{"before taking a request from the queue", func(resources *MemoryPersistence.ResourceReader, _ *MemoryPersistence.ScheduleStore) {
			resources.PanicOnReadAllRooms = "simulated storage panic"
		}},
	}

	for _, test_case := range cases {
		t.Run(test_case.name, func(t *testing.T) {
			resources := MemoryPersistence.SmallUniversity()
			schedules := MemoryPersistence.NewScheduleStore()
			router := setup_generation_router(t, resources, schedules)

			test_case.inject(resources, schedules)

			assert_failed_with(t, request_generation_and_wait(t, router), "simulated storage panic")

			// the worker stopped cleanly: the next request runs normally
			resources.PanicOnReadAllRooms = nil
			schedules.PanicOnLoad = nil

			if result := request_generation_and_wait(t, router); result.Status != RouteGlobals.SchedGenStatusSuccess {
				t.Fatalf("follow-up generation: status %q, message %q", result.Status, result.Message)
			}
		})
	}
}

// The checks added for V1 and V2 must not get in the way of a normal generation.
func TestGenerateScheduleSucceedsOnConsistentSchedule(t *testing.T) {
	resources := MemoryPersistence.SmallUniversity()
	schedules := MemoryPersistence.NewScheduleStore() // nothing stored yet: starts from an empty schedule

	result := request_generation_and_wait(t, setup_generation_router(t, resources, schedules))

	if result.Status != RouteGlobals.SchedGenStatusSuccess {
		t.Fatalf("status %q, message %q", result.Status, result.Message)
	}

	if len(result.FitnessProgressionDepartment) != RoutesV1.TOTAL_GENERATION {
		t.Fatalf("got %d fitness values, want one per generation (%d)", len(result.FitnessProgressionDepartment), RoutesV1.TOTAL_GENERATION)
	}

	stored, has_stored := schedules.Stored(test_semester)

	if !has_stored || len(stored) != MemoryPersistence.SmallUniversitySections {
		t.Fatalf("stored schedule: present %t, %d sections, want %d", has_stored, len(stored), MemoryPersistence.SmallUniversitySections)
	}

	curriculums, _ := resources.ReadAllCurriculum()
	rooms, _ := resources.ReadAllRooms()

	if errs := stored.VerticalValidation(rooms); len(errs) > 0 {
		t.Fatalf("generated schedule has clashes: %v", errs)
	}

	if errs := GeneticAlgorithm.HorizontalValidation(stored, curriculums, nil, test_semester); len(errs) > 0 {
		t.Fatalf("generated schedule does not match the curriculum: %v", errs)
	}
}
