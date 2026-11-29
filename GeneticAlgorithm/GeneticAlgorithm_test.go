package GeneticAlgorithm_test

import (
	"strings"
	"testing"

	"github.com/mrdcvlsc/TuneTableBackend/GeneticAlgorithm"
	"github.com/mrdcvlsc/TuneTableBackend/Schedule"
	"github.com/mrdcvlsc/TuneTableBackend/StorageResources"
	"github.com/mrdcvlsc/TuneTableBackend/Tests/MemoryPersistence"
)

// V2: RunGeneticAlgorithm assumed the base schedule has exactly one timetable per section of
// the curricula. A longer base hit the "OPPSv1" assertion (log.Panicf) in the mutation step and
// a shorter one indexed past its end; inside the generation worker either panic ended the process.
func TestRunGeneticAlgorithmRejectsBaseScheduleWithWrongSectionCount(t *testing.T) {
	resources := MemoryPersistence.SmallUniversity()
	persistence := &StorageResources.Persistence{ReaderService: resources}

	curriculums, _ := resources.ReadAllCurriculum()
	rooms, _ := resources.ReadAllRooms()
	departments, _ := resources.ReadAllDepartments()

	default_encoding_resource, err := GeneticAlgorithm.ReadDefaultEncodingResource(persistence)

	if err != nil {
		t.Fatalf("ReadDefaultEncodingResource: %v", err)
	}

	cases := []struct {
		name     string
		sections int
	}{
		{"longer than the curricula", MemoryPersistence.SmallUniversitySections + 1},
		{"shorter than the curricula", MemoryPersistence.SmallUniversitySections - 1},
	}

	for _, test_case := range cases {
		t.Run(test_case.name, func(t *testing.T) {
			base := make(Schedule.UniTimeTables, test_case.sections)

			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("RunGeneticAlgorithm panicked instead of returning an error: %v", recovered)
				}
			}()

			best, best_resource, err := GeneticAlgorithm.RunGeneticAlgorithm(
				base, curriculums, rooms, GeneticAlgorithm.GenerateMapDeptIdToDepartment(departments),
				default_encoding_resource, default_encoding_resource,
				map[uint16]bool{MemoryPersistence.DepartmentID: true}, 0,
				4, 1, // a small population and one generation are enough to reach the mutation step
				persistence, nil,
			)

			if err == nil {
				t.Fatal("expected an error for a base schedule whose length does not match the curricula")
			}

			if !strings.Contains(err.Error(), "section timetables") {
				t.Fatalf("error %q does not explain the length mismatch", err)
			}

			if best != nil || best_resource != nil {
				t.Fatal("expected no schedule and no encoding resource alongside the error")
			}
		})
	}
}
