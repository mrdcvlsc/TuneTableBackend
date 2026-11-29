package RoutesV1_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/mrdcvlsc/TuneTableBackend/Resources/Curriculum"
	"github.com/mrdcvlsc/TuneTableBackend/RouteGlobals"
	"github.com/mrdcvlsc/TuneTableBackend/Routes/RoutesV1"
	"github.com/mrdcvlsc/TuneTableBackend/Schedule"
	"github.com/mrdcvlsc/TuneTableBackend/StorageResources"
	"github.com/mrdcvlsc/TuneTableBackend/StorageSchedule"
	"github.com/mrdcvlsc/TuneTableBackend/Tests/MemoryPersistence"
)

// A semester schedule has no labels: a section's time table is found by walking the curricula
// in CurriculumID order. These tests check that PATCH curriculum_update keeps every other
// curriculum's time tables at the positions that walk expects (bug V3).

const first_curriculum_id, second_curriculum_id uint16 = 1, 2

// two curricula of the fixture department, each with one active year level whose
// 1st and 2nd semester have the given section counts.
func two_curricula_university(first_sections, second_sections [2]int) *MemoryPersistence.ResourceReader {
	resources := MemoryPersistence.SmallUniversity()
	subject := resources.Subjects[0]

	curriculum := func(id uint16, code string, sections [2]int) Curriculum.Curriculum {
		return Curriculum.Curriculum{
			CurriculumID: id, CurriculumName: "Curriculum " + code, CurriculumCode: code,
			DepartmentID: MemoryPersistence.DepartmentID,
			YearLevels: []Curriculum.YearLevel{{
				Name: "1st Year", IsActive: true,
				Semesters: []Curriculum.Semester{
					{Name: "1st Semester", Sections: sections[0], Subjects: []Curriculum.Subject{subject}},
					{Name: "2nd Semester", Sections: sections[1], Subjects: []Curriculum.Subject{subject}},
				},
			}},
		}
	}

	resources.Curriculums = []Curriculum.Curriculum{
		curriculum(first_curriculum_id, "C1", first_sections),
		curriculum(second_curriculum_id, "C2", second_sections),
	}

	return resources
}

// a time table holding one half-hour class at a time slot unique to n, so time tables
// can be told apart after re-indexing and never clash with each other.
func marker(n int) Schedule.WeekTimeTable {
	var week Schedule.WeekTimeTable
	MemoryPersistence.PlaceBlock(&week, n%6, n%24, 1, MemoryPersistence.SubjectID, 1, 1)
	return week
}

func markers(ns ...int) Schedule.UniTimeTables {
	university_schedule := make(Schedule.UniTimeTables, 0, len(ns))
	for _, n := range ns {
		if n < 0 {
			university_schedule = append(university_schedule, Schedule.WeekTimeTable{}) // empty section
		} else {
			university_schedule = append(university_schedule, marker(n))
		}
	}
	return university_schedule
}

// names each time table ("m3", "empty") for readable failure messages.
func describe(university_schedule Schedule.UniTimeTables) string {
	names := make([]string, 0, len(university_schedule))

	for _, week := range university_schedule {
		name := "?"

		if week == (Schedule.WeekTimeTable{}) {
			name = "empty"
		}

		for n := 0; n < 24; n++ {
			if week == marker(n) {
				name = fmt.Sprintf("m%d", n)
			}
		}

		names = append(names, name)
	}

	return "[" + strings.Join(names, " ") + "]"
}

func setup_curriculum_router(t *testing.T, resources *MemoryPersistence.ResourceReader, schedules *MemoryPersistence.ScheduleStore) *gin.Engine {
	t.Helper()

	t.Setenv("AUTH", "")

	RouteGlobals.ResourcesPersistence = &StorageResources.Persistence{
		ReaderService: resources,
		WriterService: &MemoryPersistence.ResourceWriter{Resources: resources},
	}
	RouteGlobals.SchedulePersistence = &StorageSchedule.Persistence{LoadService: schedules, SaveService: schedules}

	RouteGlobals.InitializeCachedUniversitySchedule()
	RouteGlobals.ClearCachedUniversitySchedule()
	t.Cleanup(RouteGlobals.ClearCachedUniversitySchedule)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.PATCH("/v1/curriculum_update", RoutesV1.PatchCurriculum)

	return router
}

// sends the stored curriculum, changed by `edit`, to PATCH curriculum_update.
func patch_curriculum(t *testing.T, router *gin.Engine, resources *MemoryPersistence.ResourceReader, id uint16, edit func(*Curriculum.Curriculum)) *httptest.ResponseRecorder {
	t.Helper()

	stored, _ := resources.ReadCurriculum(id)

	if stored == nil {
		stored = &Curriculum.Curriculum{CurriculumID: id}
	}

	edit(stored)

	body, err := json.Marshal(stored)

	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPatch, "/v1/curriculum_update", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	return response
}

func set_sections(semester, sections int) func(*Curriculum.Curriculum) {
	return func(curriculum *Curriculum.Curriculum) {
		curriculum.YearLevels[0].Semesters[semester].Sections = sections
	}
}

func assert_status(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()

	if response.Code != want {
		t.Fatalf("PATCH curriculum_update: status %d, want %d (body %q)", response.Code, want, response.Body.String())
	}
}

func assert_stored(t *testing.T, schedules *MemoryPersistence.ScheduleStore, semester int, want Schedule.UniTimeTables) {
	t.Helper()

	stored, _ := schedules.Stored(semester)

	if describe(stored) != describe(want) {
		t.Fatalf("semester %d schedule is %s, want %s", semester, describe(stored), describe(want))
	}
}

// V3: when a curriculum's sections in one semester dropped to 0, that semester was skipped,
// so the curriculum's old time tables stayed and every later curriculum read the wrong ones.
func TestPatchCurriculumRemovingASemestersSectionsKeepsLaterSectionsAligned(t *testing.T) {
	resources := two_curricula_university([2]int{2, 1}, [2]int{2, 1})
	schedules := MemoryPersistence.NewScheduleStore()
	schedules.SaveSchedules(markers(0, 1, 2, 3), 0) // C1a C1b C2a C2b
	schedules.SaveSchedules(markers(10, 11), 1)     // C1a C2a

	router := setup_curriculum_router(t, resources, schedules)

	assert_status(t, patch_curriculum(t, router, resources, first_curriculum_id, set_sections(0, 0)), http.StatusOK)

	assert_stored(t, schedules, 0, markers(2, 3)) // only C2's time tables remain, in place
	assert_stored(t, schedules, 1, markers(10, 11))

	if updated, _ := resources.ReadCurriculum(first_curriculum_id); updated.YearLevels[0].Semesters[0].Sections != 0 {
		t.Fatal("the curriculum itself was not updated")
	}
}

// V3, other direction: a curriculum that had no sections in a semester got its new (empty)
// time tables appended at the end of the schedule instead of at its own position.
func TestPatchCurriculumAddingSectionsToAnEmptySemesterInsertsThemInPlace(t *testing.T) {
	resources := two_curricula_university([2]int{2, 0}, [2]int{2, 1})
	schedules := MemoryPersistence.NewScheduleStore()
	schedules.SaveSchedules(markers(0, 1, 2, 3), 0) // C1a C1b C2a C2b
	schedules.SaveSchedules(markers(10), 1)         // C2a

	router := setup_curriculum_router(t, resources, schedules)

	assert_status(t, patch_curriculum(t, router, resources, first_curriculum_id, set_sections(1, 1)), http.StatusOK)

	assert_stored(t, schedules, 0, markers(0, 1, 2, 3))
	assert_stored(t, schedules, 1, markers(-1, 10)) // new empty C1a first, then C2a
}

// Changing a section count that stays above 0 already worked; it must keep working.
func TestPatchCurriculumChangingSectionCountsKeepsExistingTimetables(t *testing.T) {
	resources := two_curricula_university([2]int{2, 1}, [2]int{2, 1})
	schedules := MemoryPersistence.NewScheduleStore()
	schedules.SaveSchedules(markers(0, 1, 2, 3), 0)
	schedules.SaveSchedules(markers(10, 11), 1)

	router := setup_curriculum_router(t, resources, schedules)

	assert_status(t, patch_curriculum(t, router, resources, first_curriculum_id, set_sections(0, 3)), http.StatusOK)
	assert_stored(t, schedules, 0, markers(0, 1, -1, 2, 3)) // new section C1c is empty

	assert_status(t, patch_curriculum(t, router, resources, first_curriculum_id, set_sections(0, 1)), http.StatusOK)
	assert_stored(t, schedules, 0, markers(0, 2, 3)) // C1b and C1c dropped
	assert_stored(t, schedules, 1, markers(10, 11))
}

// The new section positions come from the stored curriculum, so an unknown ID cannot be
// re-indexed. It used to append phantom sections to every semester and then answer 400 (V4).
func TestPatchCurriculumRejectsUnknownCurriculumWithoutTouchingSchedules(t *testing.T) {
	resources := two_curricula_university([2]int{2, 1}, [2]int{2, 1})
	schedules := MemoryPersistence.NewScheduleStore()
	schedules.SaveSchedules(markers(0, 1, 2, 3), 0)
	schedules.SaveSchedules(markers(10, 11), 1)

	router := setup_curriculum_router(t, resources, schedules)

	unknown := func(curriculum *Curriculum.Curriculum) {
		*curriculum = two_curricula_university([2]int{2, 1}, [2]int{2, 1}).Curriculums[0]
		curriculum.CurriculumID = 999
	}

	assert_status(t, patch_curriculum(t, router, resources, 999, unknown), http.StatusNotFound)
	assert_stored(t, schedules, 0, markers(0, 1, 2, 3))
	assert_stored(t, schedules, 1, markers(10, 11))
}

// A stored schedule that already does not line up with the curricula cannot be re-indexed
// safely; the update must be refused before anything is saved.
func TestPatchCurriculumRefusesStoredScheduleWithWrongSectionCount(t *testing.T) {
	resources := two_curricula_university([2]int{2, 1}, [2]int{2, 1})
	schedules := MemoryPersistence.NewScheduleStore()
	schedules.SaveSchedules(markers(0, 1, 2, 3, 4), 0) // one time table too many
	schedules.SaveSchedules(markers(10, 11), 1)

	router := setup_curriculum_router(t, resources, schedules)

	response := patch_curriculum(t, router, resources, first_curriculum_id, set_sections(1, 2))

	assert_status(t, response, http.StatusConflict)
	assert_stored(t, schedules, 0, markers(0, 1, 2, 3, 4))
	assert_stored(t, schedules, 1, markers(10, 11)) // semester 1 was valid, but must not change alone

	if updated, _ := resources.ReadCurriculum(first_curriculum_id); updated.YearLevels[0].Semesters[1].Sections != 1 {
		t.Fatal("the curriculum was updated although its schedules were not")
	}
}
