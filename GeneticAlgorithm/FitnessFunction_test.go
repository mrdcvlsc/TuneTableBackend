package GeneticAlgorithm_test

import (
	"testing"

	"github.com/mrdcvlsc/TuneTableBackend/GeneticAlgorithm"
	"github.com/mrdcvlsc/TuneTableBackend/Schedule"
	"github.com/mrdcvlsc/TuneTableBackend/StorageResources"
)

func TestEmptyScheduleFitness(t *testing.T) {
	persistence := StorageResources.Persistence{ReaderService: &StorageResources.JsonReader{}}

	curriculums, err_all_curriculums := persistence.ReaderService.ReadAllCurriculum()

	if err_all_curriculums != nil {
		t.Fatal(err_all_curriculums)
	}

	uni_sched := GeneticAlgorithm.NewEmptyIndividual(curriculums, GeneticAlgorithm.TERM_1ST_SEMESTER)

	fitness := GeneticAlgorithm.MeasureUniSchedBasicFitness(uni_sched, curriculums, nil, GeneticAlgorithm.TERM_1ST_SEMESTER)
	t.Logf("empty schedule fitness : %f", fitness)

	for range 50 {
		uni_sched = append(uni_sched, Schedule.WeekTimeTable{})
	}

	fitness_of_empty_schedules := GeneticAlgorithm.MeasureUniSchedBasicFitness(uni_sched, curriculums, nil, GeneticAlgorithm.TERM_1ST_SEMESTER)

	empty_fitness := -24.0

	if fitness_of_empty_schedules != empty_fitness {
		t.Fatalf("fitness of empty schedules should be equal %f, but got %f", empty_fitness, fitness_of_empty_schedules)
	}
}

func TestGeneratedScheduleFitness(t *testing.T) {
	persistence := StorageResources.Persistence{ReaderService: &StorageResources.JsonReader{}}
	target_semester := 0

	////////////////////////////////////////////////////////////////////////////////////////

	departments, err_all_departments := persistence.ReaderService.ReadAllDepartments()

	if err_all_departments != nil {
		t.Fatal(err_all_departments)
	}

	rooms, err_all_rooms := persistence.ReaderService.ReadAllRooms()

	if err_all_rooms != nil {
		t.Fatal(err_all_rooms)
	}

	curriculums, err_all_curriculums := persistence.ReaderService.ReadAllCurriculum()

	if err_all_curriculums != nil {
		t.Fatal(err_all_curriculums)
	}

	dept_id_to_department := GeneticAlgorithm.GenerateMapDeptIdToDepartment(departments)

	////////////////////////////////////////////////////////////////////////////////////////

	default_encoding_resource, err_read_default_encoding_resource := GeneticAlgorithm.ReadDefaultEncodingResource(&persistence)

	if err_read_default_encoding_resource != nil {
		t.Fatal(err_read_default_encoding_resource)
	}

	////////////////////////////////////////////////////////////////////////////////////////

	var new_university_schedule *Schedule.UniTimeTables

	for i := 0; i < 50; i++ {
		empty_university_schedule := GeneticAlgorithm.NewEmptyIndividual(curriculums, target_semester)

		university_schedules, encoding_resource, err := GeneticAlgorithm.EncodeIndividualGenome(
			empty_university_schedule,
			curriculums,
			dept_id_to_department, default_encoding_resource, nil,
			target_semester, 0,
		)

		if len(university_schedules) == 0 {
			t.Fatal("No university schedules generated")
		}

		if university_schedules == nil {
			t.Fatalf("returned a nil university schedule : loop iteration %d\n", i)
		}

		if university_schedules.IsEmpty() {
			t.Fatalf("returned an empty university schedule : loop iteration %d\n", i)
		}

		err_vertical_validations := university_schedules.VerticalValidation(rooms)

		for _, e := range err_vertical_validations {
			t.Error(e)
		}

		if err == nil {
			err_horizontal_validations := GeneticAlgorithm.HorizontalValidation(
				university_schedules,
				curriculums, nil, target_semester,
			)

			for _, e := range err_horizontal_validations {
				t.Fatal(e)
			}
		}

		if encoding_resource != nil && err == nil {
			new_university_schedule = &university_schedules
			break
		}
	}

	fitness := GeneticAlgorithm.MeasureUniSchedBasicFitness(*new_university_schedule, curriculums, nil, target_semester)

	if fitness >= -12.0 && fitness <= 12.0 {
		t.Logf("generated schedule fitness : %f", fitness)
	} else {
		t.Fatalf("generated schedule fitness : %f", fitness)
	}
}

func TestClassAfter5pmFitness(t *testing.T) {
	// time slot index 20 is 17:00 (07:00 start, 2 slots per hour).
	const slot_5pm = 20

	// monday: 07:00-11:00 and 13:00-15:00, lunch (slots 8-11) left free.
	var before_5pm Schedule.WeekTimeTable

	for _, time_slot := range []int{0, 1, 2, 3, 4, 5, 6, 7, 12, 13, 14, 15} {
		before_5pm[0][time_slot].SetSubjectID(1)
	}

	// same week, but the 14:30 class is moved to 17:00.
	after_5pm := before_5pm
	after_5pm[0][15].SetSubjectID(0)
	after_5pm[0][slot_5pm].SetSubjectID(1)

	fitness_before_5pm := GeneticAlgorithm.MeasureWeekTimeTableBasicFitness(before_5pm)
	fitness_after_5pm := GeneticAlgorithm.MeasureWeekTimeTableBasicFitness(after_5pm)

	t.Logf("classes before 5pm fitness : %f", fitness_before_5pm)
	t.Logf("class at/after 5pm fitness : %f", fitness_after_5pm)

	if fitness_before_5pm <= fitness_after_5pm {
		t.Fatalf("week with classes only before 5pm should score higher (%f) than the same week with a class at 5pm (%f)", fitness_before_5pm, fitness_after_5pm)
	}

	// boundary: a 16:30 class (slot 19) ends at 17:00, so it is not after 5pm.
	ends_at_5pm := before_5pm
	ends_at_5pm[0][15].SetSubjectID(0)
	ends_at_5pm[0][slot_5pm-1].SetSubjectID(1)

	fitness_ends_at_5pm := GeneticAlgorithm.MeasureWeekTimeTableBasicFitness(ends_at_5pm)
	t.Logf("class ending at 5pm fitness : %f", fitness_ends_at_5pm)

	if fitness_ends_at_5pm != fitness_before_5pm {
		t.Fatalf("a class ending at 5pm should not be penalized: expected %f, got %f", fitness_before_5pm, fitness_ends_at_5pm)
	}
}
