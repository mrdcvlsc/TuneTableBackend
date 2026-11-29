// Package MemoryPersistence provides in-memory implementations of the backend's
// persistence interfaces and a tiny university fixture, so tests can run routes and
// the genetic algorithm without touching TuneTableTemporaryData or MongoDB.
//
// It is only meant to be imported by tests.
package MemoryPersistence

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/mrdcvlsc/TuneTableBackend/Resources/Curriculum"
	"github.com/mrdcvlsc/TuneTableBackend/Resources/Departments"
	"github.com/mrdcvlsc/TuneTableBackend/Resources/Instructors"
	"github.com/mrdcvlsc/TuneTableBackend/Resources/Rooms"
	"github.com/mrdcvlsc/TuneTableBackend/Schedule"
)

////////////////////////////////////////////////////////////////////////////////////
//                                  FIXTURE
////////////////////////////////////////////////////////////////////////////////////

const (
	DepartmentID uint16 = 1 // the only non-general department of the fixture
	CurriculumID uint16 = 1
	SubjectID    uint16 = 1 // a 1-hour lecture, so one block of 2 time slots

	// the number of sections (and so section timetables) the fixture has in semester 0.
	SmallUniversitySections int = 2
)

// SmallUniversity returns a university with the general department and one department.
// That department has two instructors, two lecture rooms and one curriculum: one active
// year level whose 1st semester has 2 sections taking a single 1-hour lecture subject.
func SmallUniversity() *ResourceReader {
	subject := Curriculum.Subject{ID: SubjectID, Code: "TEST 1", Name: "Test Subject", LecHours: 1}

	return &ResourceReader{
		Departments: []Departments.Department{
			{DepartmentID: 0, Code: "GEN", Name: "General"},
			{DepartmentID: DepartmentID, Code: "TST", Name: "Test Department"},
		},
		Curriculums: []Curriculum.Curriculum{{
			CurriculumID:   CurriculumID,
			CurriculumName: "Test Curriculum",
			CurriculumCode: "TC",
			DepartmentID:   DepartmentID,
			YearLevels: []Curriculum.YearLevel{{
				Name:     "1st Year",
				IsActive: true,
				Semesters: []Curriculum.Semester{{
					Name:     "1st Semester",
					Sections: SmallUniversitySections,
					Subjects: []Curriculum.Subject{subject},
				}},
			}},
		}},
		Subjects: []Curriculum.Subject{subject},
		Instructors: []Instructors.Instructor{
			{InstructorID: 1, DepartmentID: DepartmentID, FirstName: "Ada", MiddleInitial: "B", LastName: "One"},
			{InstructorID: 2, DepartmentID: DepartmentID, FirstName: "Alan", MiddleInitial: "M", LastName: "Two"},
		},
		Rooms: []Rooms.Room{
			{RoomID: 1, DepartmentID: DepartmentID, Capacity: 1, RoomType: Rooms.ROOM_TYPE_LEC, Name: "R1"},
			{RoomID: 2, DepartmentID: DepartmentID, Capacity: 1, RoomType: Rooms.ROOM_TYPE_LEC, Name: "R2"},
		},
	}
}

// PlaceBlock books `size` consecutive time slots of `day`, starting at `start`, in a section's week.
func PlaceBlock(week *Schedule.WeekTimeTable, day, start, size int, subject_id, instructor_id, room_id uint16) {
	for time_slot := start; time_slot < start+size; time_slot++ {
		week[day][time_slot].Set(subject_id, instructor_id, room_id)
	}
}

////////////////////////////////////////////////////////////////////////////////////
//                                RESOURCES
////////////////////////////////////////////////////////////////////////////////////

// ResourceReader serves resources from memory. Like the JSON reader, every read returns
// a fresh copy, and a single read of a missing ID returns (nil, nil). Use a ResourceWriter
// on the same reader to give routes write access.
//
// Set PanicOnReadAllRooms to make ReadAllRooms panic with that value, which simulates
// a storage adapter that panics (the MongoDB reader panics on undecodable documents).
type ResourceReader struct {
	Departments []Departments.Department
	Curriculums []Curriculum.Curriculum
	Subjects    []Curriculum.Subject
	Instructors []Instructors.Instructor
	Rooms       []Rooms.Room

	PanicOnReadAllRooms any

	mutex sync.RWMutex // guards the slices above against a ResourceWriter
}

// returns a copy of one of the reader's slices under its read lock.
func read_all[T any](r *ResourceReader, items *[]T) []T {
	r.mutex.RLock()
	defer r.mutex.RUnlock()

	return deep_copy(*items)
}

func (r *ResourceReader) ReadAllCurriculum() ([]Curriculum.Curriculum, error) {
	return read_all(r, &r.Curriculums), nil
}

func (r *ResourceReader) ReadCurriculum(curriculum_id uint16) (*Curriculum.Curriculum, error) {
	for _, curriculum := range read_all(r, &r.Curriculums) {
		if curriculum.CurriculumID == curriculum_id {
			return &curriculum, nil
		}
	}

	return nil, nil
}

func (r *ResourceReader) ReadAllSubjects() ([]Curriculum.Subject, error) {
	return read_all(r, &r.Subjects), nil
}

func (r *ResourceReader) ReadSubject(subject_id uint16) (*Curriculum.Subject, error) {
	for _, subject := range read_all(r, &r.Subjects) {
		if subject.ID == subject_id {
			return &subject, nil
		}
	}

	return nil, nil
}

func (r *ResourceReader) ReadAllDepartments() ([]Departments.Department, error) {
	return read_all(r, &r.Departments), nil
}

func (r *ResourceReader) ReadDepartment(department_id uint16) (*Departments.Department, error) {
	for _, department := range read_all(r, &r.Departments) {
		if department.DepartmentID == department_id {
			return &department, nil
		}
	}

	return nil, nil
}

func (r *ResourceReader) ReadAllInstructors() ([]Instructors.Instructor, error) {
	return read_all(r, &r.Instructors), nil
}

func (r *ResourceReader) ReadInstructor(instructor_id uint16) (*Instructors.Instructor, error) {
	for _, instructor := range read_all(r, &r.Instructors) {
		if instructor.InstructorID == instructor_id {
			return &instructor, nil
		}
	}

	return nil, nil
}

func (r *ResourceReader) ReadDepartmentInstructors(department_id int) ([]Instructors.Instructor, error) {
	department_instructors := make([]Instructors.Instructor, 0)

	for _, instructor := range read_all(r, &r.Instructors) {
		if int(instructor.DepartmentID) == department_id {
			department_instructors = append(department_instructors, instructor)
		}
	}

	return department_instructors, nil
}

func (r *ResourceReader) ReadAllRooms() ([]Rooms.Room, error) {
	if r.PanicOnReadAllRooms != nil {
		panic(r.PanicOnReadAllRooms)
	}

	return read_all(r, &r.Rooms), nil
}

func (r *ResourceReader) ReadRoom(room_id uint16) (*Rooms.Room, error) {
	for _, room := range read_all(r, &r.Rooms) {
		if room.RoomID == room_id {
			return &room, nil
		}
	}

	return nil, nil
}

// ResourceWriter changes the data of a ResourceReader, following the JSON writer's rules:
// a create needs a zero ID and gets the highest ID + 1, and updating or deleting a missing
// ID is an error. It does not repeat the JSON writer's other checks (room name and capacity,
// copying subject changes into curricula).
type ResourceWriter struct {
	Resources *ResourceReader
}

func (w *ResourceWriter) CreateDepartment(new_department Departments.Department) error {
	_, err := create_item(w.Resources, &w.Resources.Departments, new_department, department_id)
	return err
}

func (w *ResourceWriter) UpdateDepartment(department Departments.Department) error {
	return update_item(w.Resources, w.Resources.Departments, department, department_id)
}

func (w *ResourceWriter) DeleteDepartment(id uint16) error {
	return delete_item(w.Resources, &w.Resources.Departments, id, department_id)
}

func (w *ResourceWriter) CreateSubject(new_subject Curriculum.Subject) error {
	_, err := create_item(w.Resources, &w.Resources.Subjects, new_subject, subject_id)
	return err
}

func (w *ResourceWriter) UpdateSubject(subject Curriculum.Subject) error {
	return update_item(w.Resources, w.Resources.Subjects, subject, subject_id)
}

func (w *ResourceWriter) DeleteSubject(id uint16) error {
	return delete_item(w.Resources, &w.Resources.Subjects, id, subject_id)
}

func (w *ResourceWriter) CreateCurriculum(new_curriculum Curriculum.Curriculum) (uint16, error) {
	return create_item(w.Resources, &w.Resources.Curriculums, new_curriculum, curriculum_id)
}

func (w *ResourceWriter) UpdateCurriculum(curriculum Curriculum.Curriculum) error {
	return update_item(w.Resources, w.Resources.Curriculums, curriculum, curriculum_id)
}

func (w *ResourceWriter) DeleteCurriculum(id uint16) error {
	return delete_item(w.Resources, &w.Resources.Curriculums, id, curriculum_id)
}

func (w *ResourceWriter) CreateInstructor(new_instructor Instructors.Instructor) error {
	_, err := create_item(w.Resources, &w.Resources.Instructors, new_instructor, instructor_id)
	return err
}

func (w *ResourceWriter) UpdateInstructor(instructor Instructors.Instructor) error {
	return update_item(w.Resources, w.Resources.Instructors, instructor, instructor_id)
}

func (w *ResourceWriter) DeleteInstructor(id uint16) error {
	return delete_item(w.Resources, &w.Resources.Instructors, id, instructor_id)
}

func (w *ResourceWriter) CreateRoom(new_room Rooms.Room) error {
	_, err := create_item(w.Resources, &w.Resources.Rooms, new_room, room_id)
	return err
}

func (w *ResourceWriter) UpdateRoom(room Rooms.Room) error {
	return update_item(w.Resources, w.Resources.Rooms, room, room_id)
}

func (w *ResourceWriter) DeleteRoom(id uint16) error {
	return delete_item(w.Resources, &w.Resources.Rooms, id, room_id)
}

func department_id(d *Departments.Department) *uint16 { return &d.DepartmentID }
func subject_id(s *Curriculum.Subject) *uint16        { return &s.ID }
func curriculum_id(c *Curriculum.Curriculum) *uint16  { return &c.CurriculumID }
func instructor_id(i *Instructors.Instructor) *uint16 { return &i.InstructorID }
func room_id(r *Rooms.Room) *uint16                   { return &r.RoomID }

func create_item[T any](r *ResourceReader, items *[]T, item T, id func(*T) *uint16) (uint16, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	if *id(&item) != 0 {
		return 0, errors.New("cannot create an item with a non-zero ID")
	}

	new_id := uint16(1)

	for i := range *items {
		if existing_id := *id(&(*items)[i]); existing_id >= new_id {
			new_id = existing_id + 1
		}
	}

	*id(&item) = new_id
	*items = append(*items, deep_copy(item))

	return new_id, nil
}

func update_item[T any](r *ResourceReader, items []T, item T, id func(*T) *uint16) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	for i := range items {
		if *id(&items[i]) == *id(&item) {
			items[i] = deep_copy(item)
			return nil
		}
	}

	return fmt.Errorf("the item with ID %d does not exist", *id(&item))
}

func delete_item[T any](r *ResourceReader, items *[]T, target_id uint16, id func(*T) *uint16) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	for i := range *items {
		if *id(&(*items)[i]) == target_id {
			*items = append((*items)[:i], (*items)[i+1:]...)
			return nil
		}
	}

	return fmt.Errorf("the item with ID %d does not exist", target_id)
}

////////////////////////////////////////////////////////////////////////////////////
//                                SCHEDULES
////////////////////////////////////////////////////////////////////////////////////

// ScheduleStore keeps semester schedules in memory. A semester that was never saved
// loads as os.ErrNotExist, like a missing .sched file, so the routes build an empty one.
//
// Set PanicOnLoad (before a request starts) to make LoadSchedules panic with that value.
type ScheduleStore struct {
	mutex sync.Mutex
	saved map[int]Schedule.UniTimeTables

	PanicOnLoad any
}

func NewScheduleStore() *ScheduleStore {
	return &ScheduleStore{saved: make(map[int]Schedule.UniTimeTables)}
}

func (s *ScheduleStore) LoadSchedules(semester int) (Schedule.UniTimeTables, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.PanicOnLoad != nil {
		panic(s.PanicOnLoad)
	}

	university_schedule, has_semester := s.saved[semester]

	if !has_semester {
		return nil, os.ErrNotExist
	}

	return copy_schedule(university_schedule), nil
}

func (s *ScheduleStore) SaveSchedules(university_schedule Schedule.UniTimeTables, semester int) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.saved[semester] = copy_schedule(university_schedule)

	return nil
}

func (s *ScheduleStore) DeleteSchedules(semester int) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, has_semester := s.saved[semester]; !has_semester {
		return os.ErrNotExist
	}

	delete(s.saved, semester)

	return nil
}

// Stored returns a copy of what was last saved for the semester, for assertions.
func (s *ScheduleStore) Stored(semester int) (Schedule.UniTimeTables, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	university_schedule, has_semester := s.saved[semester]

	return copy_schedule(university_schedule), has_semester
}

////////////////////////////////////////////////////////////////////////////////////

// week time tables are arrays, so copying the slice copies every time slot.
func copy_schedule(university_schedule Schedule.UniTimeTables) Schedule.UniTimeTables {
	if university_schedule == nil {
		return nil
	}

	copied := make(Schedule.UniTimeTables, len(university_schedule))
	copy(copied, university_schedule)

	return copied
}

// copies through JSON, the same round trip the JSON storage does, so nested slices
// (year levels, semesters, subjects) are never shared with the caller.
func deep_copy[T any](value T) T {
	encoded, err := json.Marshal(value)

	if err != nil {
		panic(err)
	}

	var copied T

	if err := json.Unmarshal(encoded, &copied); err != nil {
		panic(err)
	}

	return copied
}
