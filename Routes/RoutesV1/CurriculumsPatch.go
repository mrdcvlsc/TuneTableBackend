package RoutesV1

import (
	"fmt"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/mrdcvlsc/TuneTableBackend/Auth"
	"github.com/mrdcvlsc/TuneTableBackend/GeneticAlgorithm"
	"github.com/mrdcvlsc/TuneTableBackend/Resources/Curriculum"
	"github.com/mrdcvlsc/TuneTableBackend/RouteGlobals"
	"github.com/mrdcvlsc/TuneTableBackend/Schedule"
	"github.com/mrdcvlsc/TuneTableBackend/Utils"
)

type CurriculumSectionKey struct {
	YearLevelIndex int
	SemesterIndex  int
	SectionIndex   int
}

/*
PATCH:

	"/curriculum_update"

this route will always fail if the curriculum being edited has no section by default,
so the system should always add a curriculum that has at least one section.
*/
func PatchCurriculum(ctx *gin.Context) {

	if is_success := Auth.IsAuthSuccess(ctx); !is_success {
		return
	}

	update_curriculum := Curriculum.Curriculum{}

	if err := ctx.BindJSON(&update_curriculum); err != nil {
		log.Print("PatchCurriculum: [json-bind-failed]", err)
		ctx.String(http.StatusBadRequest, "we're unable to read the updated curriculum data")
		return
	}

	// check if the new updated curriculum have at least 1 section

	updated_total_sections := update_curriculum.GetTotalSections()

	if updated_total_sections <= 0 {
		log.Print("PatchCurriculum: updating a curriculum without any sections are not allowed")
		ctx.String(http.StatusBadRequest, "updating a curriculum without any sections are not allowed, a curriculum should have at least 1 section")
		return
	}

	// check if a schedule is still being generated

	if RouteGlobals.IsGeneratingSchedule.Load() {
		log.Print("PatchCurriculum: [busy] you or other department(s) are still generating a schedule, please wait until the process is finished")
		ctx.String(http.StatusForbidden, "we're unable to update the curriculum right now, you or other department(s) are still generating a schedule, please wait a little while until those process are done")
		return
	}

	RouteGlobals.ReindexUniSchedMutex.Lock()
	defer RouteGlobals.ReindexUniSchedMutex.Unlock()

	// add or remove the section schedule index for the updated curriculum

	all_curriculums, err_read_all_curriculums := RouteGlobals.ResourcesPersistence.ReaderService.ReadAllCurriculum()

	if err_read_all_curriculums != nil {
		ctx.String(http.StatusInternalServerError, "we are unable retrieve the curriculums right now")
		return
	}

	// the stored curriculum gives the department to check and, through its place in the
	// curriculum order, the position of its sections in every semester schedule

	var stored_curriculum *Curriculum.Curriculum

	for idx := range all_curriculums {
		if all_curriculums[idx].CurriculumID == update_curriculum.CurriculumID {
			stored_curriculum = &all_curriculums[idx]
			break
		}
	}

	if stored_curriculum == nil {
		log.Printf("PatchCurriculum: [not-found] curriculum %d does not exist", update_curriculum.CurriculumID)
		ctx.String(http.StatusNotFound, "that curriculum does not exist")
		return
	}

	if is_allowed := Auth.IsDepartmentAllowed(ctx, stored_curriculum.DepartmentID); !is_allowed {
		return
	}

	// first rebuild every semester schedule in memory, so a semester that cannot be
	// re-indexed stops the update before any schedule is saved

	var updated_semester_schedules [Curriculum.SUPPORTED_SEMESTERS]Schedule.UniTimeTables
	var is_semester_changed [Curriculum.SUPPORTED_SEMESTERS]bool

	for selected_semester := range Curriculum.SUPPORTED_SEMESTERS {

		university_schedule, has_obtain := ObtainUniversityScheduleNoHorizontalValidation(ctx, selected_semester)

		if !has_obtain {
			return
		}

		log.Printf("PatchCurriculum: [read-not-modified] university schedule length for the %s : %d", Curriculum.SEMESTER_INDEX_NAME[selected_semester], len(university_schedule))

		// splicing a schedule that already does not line up with the curriculums would
		// move other curriculums' time tables even further from their sections

		expected_sections := Curriculum.GetTotalNumberOfSections(all_curriculums, selected_semester)

		if len(university_schedule) != expected_sections {
			index_error_msg := fmt.Sprintf(
				"indexing error, the stored %s schedule has %d section timetables but the curriculums define %d sections, "+
					"the curriculum was not updated so the stored schedules stay unchanged, please contact the developers",
				Curriculum.SEMESTER_INDEX_NAME[selected_semester], len(university_schedule), expected_sections,
			)

			log.Print("PatchCurriculum: [index-mismatch] ", index_error_msg)
			ctx.String(http.StatusConflict, index_error_msg)
			return
		}

		// find where the curriculum's chunk of time tables starts (known even when it has no
		// sections in this semester), and keep its current time tables by section

		chunk_start := -1
		chunk_length := 0
		curriculum_key_to_weekly_section_sched := make(map[CurriculumSectionKey]Schedule.WeekTimeTable)

		GeneticAlgorithm.IterateSectionsWeekSchedule(university_schedule, all_curriculums, selected_semester,
			func(indicies GeneticAlgorithm.IterIndices, values GeneticAlgorithm.IterValues) GeneticAlgorithm.IterReturnType {
				if values.Curriculum.CurriculumID == update_curriculum.CurriculumID {
					chunk_start = indicies.Usi
				}

				return GeneticAlgorithm.IterProceed
			},
			nil,
			func(indicies GeneticAlgorithm.IterIndices, values GeneticAlgorithm.IterValues) GeneticAlgorithm.IterReturnType {
				if values.Curriculum.CurriculumID == update_curriculum.CurriculumID {
					curriculum_key_to_weekly_section_sched[CurriculumSectionKey{
						YearLevelIndex: indicies.YearLevel,
						SemesterIndex:  indicies.Semester,
						SectionIndex:   indicies.Section,
					}] = university_schedule[indicies.Usi]

					chunk_length++
				}

				return GeneticAlgorithm.IterProceed
			},
		)

		updated_curriculum_schedules := rebuild_curriculum_section_schedules(update_curriculum, selected_semester, curriculum_key_to_weekly_section_sched)

		if chunk_length == 0 && len(updated_curriculum_schedules) == 0 {
			continue // the curriculum has no sections in this semester, before or after
		}

		// replace the old chunk with the rebuilt one, which may be empty

		uni_sched_left_part, _, uni_sched_right_part, err_midsection_split := Utils.MidSectionSplitInSlice(
			university_schedule, chunk_start, chunk_length,
		)

		if err_midsection_split != nil {
			log.Print("PatchCurriculum: [mid-section-err]", err_midsection_split)
			ctx.String(http.StatusInternalServerError, "we're unable to update the curriculum right now")
			return
		}

		updated_university_schedule := make(Schedule.UniTimeTables, 0, len(uni_sched_left_part)+len(updated_curriculum_schedules)+len(uni_sched_right_part))
		updated_university_schedule = append(updated_university_schedule, uni_sched_left_part...)
		updated_university_schedule = append(updated_university_schedule, updated_curriculum_schedules...)
		updated_university_schedule = append(updated_university_schedule, uni_sched_right_part...)

		updated_semester_schedules[selected_semester] = updated_university_schedule
		is_semester_changed[selected_semester] = true
	}

	// then save the changed semester schedules

	for selected_semester := range Curriculum.SUPPORTED_SEMESTERS {

		if !is_semester_changed[selected_semester] {
			continue
		}

		updated_university_schedule := updated_semester_schedules[selected_semester]

		err_save_schedules := RouteGlobals.SchedulePersistence.SaveService.SaveSchedules(updated_university_schedule, selected_semester)

		if err_save_schedules != nil {
			ctx.String(http.StatusInternalServerError, "we're unable to save the deletion of the curriculum from the university schedules right now")
			return
		}

		log.Printf("PatchCurriculum: [saved-modified] university schedule length for the %s : %d", Curriculum.SEMESTER_INDEX_NAME[selected_semester], len(updated_university_schedule))

		err_set_cache := RouteGlobals.SetCachedUniversitySchedule(selected_semester, updated_university_schedule)

		if err_set_cache != nil {
			log.Print("PatchCurriculum: the new university schedule was saved, but we're unable to cache it")
		}
	}

	//////////////////////////////////////////////////////////////////////

	err := RouteGlobals.ResourcesPersistence.WriterService.UpdateCurriculum(update_curriculum)

	if err != nil {
		log.Print(err)
		ctx.String(http.StatusBadRequest, err.Error())
		return
	}

	ctx.String(http.StatusOK, "curriculum updated successfully")
}

// builds the curriculum's time tables for one semester, in the order IterateSectionsWeekSchedule
// visits its sections: an existing section keeps its time table, a new section starts empty, and
// sections that no longer exist (or belong to an inactive year level) are dropped.
func rebuild_curriculum_section_schedules(
	updated_curriculum Curriculum.Curriculum,
	selected_semester int,
	curriculum_key_to_weekly_section_sched map[CurriculumSectionKey]Schedule.WeekTimeTable,
) []Schedule.WeekTimeTable {
	updated_curriculum_schedules := make([]Schedule.WeekTimeTable, 0)

	for yl_idx, year_level := range updated_curriculum.YearLevels {

		if !year_level.IsActive {
			continue
		}

		if selected_semester < 0 || selected_semester >= len(year_level.Semesters) {
			continue // skip invalid semester index
		}

		for section_idx := range year_level.Semesters[selected_semester].Sections {

			week_section_sched, has_key := curriculum_key_to_weekly_section_sched[CurriculumSectionKey{
				YearLevelIndex: yl_idx,
				SemesterIndex:  selected_semester,
				SectionIndex:   section_idx,
			}]

			if has_key {
				updated_curriculum_schedules = append(updated_curriculum_schedules, week_section_sched)
			} else {
				updated_curriculum_schedules = append(updated_curriculum_schedules, Schedule.WeekTimeTable{})
			}
		}
	}

	return updated_curriculum_schedules
}
