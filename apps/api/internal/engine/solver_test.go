package engine

import (
	"testing"
	"time"
)

func TestFindAvailable3DSlots_RespectsBufferAndEquipmentBottleneck(t *testing.T) {
	day := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	dayEnd := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	svc := ServiceSpec{
		ID:                1,
		Name:              "PicoSure Laser Toning",
		DurationMinutes:   45,
		BufferMinutes:     15, // Total occupied = 60m
		RequiredSkillTag:  "LASER",
		RequiredRoomType:  "LASER_SUITE",
		RequiredEquipType: "PICOSURE",
		PriceVND:          2500000,
	}

	specialists := []SpecialistCandidate{
		{ID: 1, Name: "Dr. Minh", SkillTags: []string{"LASER", "DERM"}, CommissionRate: 0.20},
		{ID: 2, Name: "Tech Lan", SkillTags: []string{"FACIAL"}, CommissionRate: 0.15}, // unqualified
	}
	rooms := []RoomCandidate{
		{ID: 1, Name: "Laser Suite A", RoomType: "LASER_SUITE"},
	}
	equip := []EquipmentCandidate{
		{ID: 10, Name: "PicoSure #1", EquipmentType: "PICOSURE"},
	}

	eqID := 10
	occupied := []ExistingReservation{
		{
			SpecialistID: 99,
			RoomID:       99,
			EquipmentID:  &eqID,
			Occupied:     Interval{Start: day, End: day.Add(60 * time.Minute)},
		},
	}

	slots := FindAvailable3DSlots(day, dayEnd, 30, svc, specialists, rooms, equip, occupied, nil)

	for _, s := range slots {
		if s.StartAt.Before(day.Add(60 * time.Minute)) {
			t.Fatalf("expected slots before 10:00 to be blocked by equipment+buffer, got %v", s.StartAt)
		}
		if s.SpecialistID != 1 {
			t.Fatalf("expected only LASER-qualified specialist #1, got #%d", s.SpecialistID)
		}
		if s.EquipmentID == nil || *s.EquipmentID != 10 {
			t.Fatalf("expected PicoSure #1 assigned, got %v", s.EquipmentID)
		}
	}
	if len(slots) != 3 { // 10:00, 10:30, 11:00
		t.Fatalf("expected 3 slots (10:00, 10:30, 11:00), got %d", len(slots))
	}
}

func TestFindAvailable3DSlots_NoEquipmentFilterSpecialistAndEmptyCases(t *testing.T) {
	day := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	dayEnd := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)

	facial := ServiceSpec{
		ID:                4,
		Name:              "HydraClinical Facial",
		DurationMinutes:   60,
		BufferMinutes:     10,
		RequiredSkillTag:  "FACIAL",
		RequiredRoomType:  "TREATMENT_ROOM",
		RequiredEquipType: "", // no equipment needed
		PriceVND:          1200000,
	}
	specs := []SpecialistCandidate{
		{ID: 3, Name: "Ngan", SkillTags: []string{"FACIAL"}},
		{ID: 4, Name: "Tram", SkillTags: []string{"FACIAL"}},
	}
	rooms := []RoomCandidate{
		{ID: 3, Name: "Room 03", RoomType: "TREATMENT_ROOM"},
	}

	// Default stepMinutes <= 0 falls back to 30 and filterSpecialistID filters cleanly
	onlyTram := 4
	slots := FindAvailable3DSlots(day, dayEnd, 0, facial, specs, rooms, nil, nil, &onlyTram)
	if len(slots) != 3 { // 09:00, 09:30, 10:00
		t.Fatalf("expected 3 slots for Tram, got %d", len(slots))
	}
	for _, s := range slots {
		if s.SpecialistID != 4 || s.EquipmentID != nil {
			t.Fatalf("unexpected slot: %+v", s)
		}
	}

	// Missing required equipment returns empty
	laser := ServiceSpec{
		DurationMinutes:   45,
		BufferMinutes:     15,
		RequiredSkillTag:  "",
		RequiredRoomType:  "",
		RequiredEquipType: "NON_EXISTENT",
	}
	if got := FindAvailable3DSlots(day, dayEnd, 30, laser, specs, rooms, nil, nil, nil); len(got) != 0 {
		t.Fatalf("expected 0 slots when equipment unavailable, got %d", len(got))
	}

	// Room busy entire window blocks all slots
	busyRoom := []ExistingReservation{
		{SpecialistID: 99, RoomID: 3, Occupied: Interval{Start: day, End: dayEnd}},
	}
	if got := FindAvailable3DSlots(day, dayEnd, 30, facial, specs, rooms, nil, busyRoom, nil); len(got) != 0 {
		t.Fatalf("expected 0 slots when room is occupied all day, got %d", len(got))
	}

	// Specialist busy entire window blocks only that specialist
	busySpec := []ExistingReservation{
		{SpecialistID: 3, RoomID: 99, Occupied: Interval{Start: day, End: dayEnd}},
	}
	got := FindAvailable3DSlots(day, dayEnd, 30, facial, specs, rooms, nil, busySpec, nil)
	if len(got) != 3 {
		t.Fatalf("expected 3 slots for free specialist #4, got %d", len(got))
	}
	for _, s := range got {
		if s.SpecialistID != 4 {
			t.Fatalf("expected specialist #4, got #%d", s.SpecialistID)
		}
	}
}

func TestFindAvailable3DSlots_SortsMultipleSpecialistsAtSameTimestamp(t *testing.T) {
	day := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	dayEnd := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	svc := ServiceSpec{DurationMinutes: 45, BufferMinutes: 15, RequiredSkillTag: "FACIAL", RequiredRoomType: "TREATMENT_ROOM"}
	specs := []SpecialistCandidate{
		{ID: 5, Name: "B", SkillTags: []string{"FACIAL"}},
		{ID: 2, Name: "A", SkillTags: []string{"FACIAL"}},
	}
	rooms := []RoomCandidate{{ID: 1, Name: "R1", RoomType: "TREATMENT_ROOM"}}

	slots := FindAvailable3DSlots(day, dayEnd, 30, svc, specs, rooms, nil, nil, nil)
	if len(slots) != 2 {
		t.Fatalf("expected 2 slots, got %d", len(slots))
	}
	if slots[0].SpecialistID != 2 || slots[1].SpecialistID != 5 {
		t.Fatalf("expected slots sorted by SpecialistID asc, got %d then %d", slots[0].SpecialistID, slots[1].SpecialistID)
	}
}

func TestComputeCommissionsAndRefundPolicy(t *testing.T) {
	c := ComputeCommissions(1800000, 0.20, true)
	if c.SpecialistAmountVND != 360000 {
		t.Fatalf("expected specialist commission 360000, got %d", c.SpecialistAmountVND)
	}
	if c.ConsultantAmountVND != 90000 {
		t.Fatalf("expected consultant commission 90000, got %d", c.ConsultantAmountVND)
	}

	cNoCons := ComputeCommissions(2000000, 0.25, false)
	if cNoCons.SpecialistAmountVND != 500000 || cNoCons.ConsultantAmountVND != 0 {
		t.Fatalf("unexpected no-consultant commission: %+v", cNoCons)
	}

	cNeg := ComputeCommissions(-500, 0.20, true)
	if cNeg.BaseSessionValueVND != 0 || cNeg.SpecialistAmountVND != 0 || cNeg.ConsultantAmountVND != 0 {
		t.Fatalf("expected negative base value clamped to 0, got %+v", cNeg)
	}

	start := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	if !EligibleForPackageRefund(start, start.Add(-3*time.Hour)) {
		t.Fatal("expected >=2h early cancel to refund package session")
	}
	if !EligibleForPackageRefund(start, start.Add(-2*time.Hour)) {
		t.Fatal("expected exact 2h boundary to refund package session")
	}
	if EligibleForPackageRefund(start, start.Add(-45*time.Minute)) {
		t.Fatal("expected <2h late cancel to forfeit package session")
	}
}

func TestComputeUtilization_ComputesBottlenecksAndExcludesCancelled(t *testing.T) {
	specs := []SpecialistCandidate{
		{ID: 1, Name: "Dr. Chau"},
		{ID: 2, Name: "Dr. Huy"},
	}
	rooms := []RoomCandidate{
		{ID: 1, Name: "Laser Suite 01"},
	}
	equip := []EquipmentCandidate{
		{ID: 1, Name: "PicoSure #1"},
	}

	eq1 := 1
	bookings := []UtilizationBooking{
		// 8 bookings * 60m = 480m on 600m day -> 80.0% utilization -> Bottleneck = true!
		{SpecialistID: 1, RoomID: 1, EquipmentID: &eq1, DurationMinutes: 360, BufferMinutes: 120, SessionValueVND: 10000000, Status: "COMPLETED"},
		{SpecialistID: 2, RoomID: 1, EquipmentID: &eq1, DurationMinutes: 90, BufferMinutes: 30, SessionValueVND: 3000000, Status: "CONFIRMED"},
		// Cancelled must NOT count toward utilization or revenue
		{SpecialistID: 2, RoomID: 1, EquipmentID: &eq1, DurationMinutes: 60, BufferMinutes: 15, SessionValueVND: 5000000, Status: "CANCELLED"},
	}

	rep := ComputeUtilization("2026-12-25", 0, specs, rooms, equip, bookings)

	if rep.BusinessDayMinutes != 600 {
		t.Fatalf("expected default 600m business day, got %d", rep.BusinessDayMinutes)
	}
	if rep.ActiveBookingsCount != 2 || rep.CompletedCount != 1 || rep.CancelledCount != 1 {
		t.Fatalf("unexpected booking counts: %+v", rep)
	}
	if rep.TotalRevenueVND != 13000000 {
		t.Fatalf("expected 13000000 revenue, got %d", rep.TotalRevenueVND)
	}
	if len(rep.Specialists) != 2 || rep.Specialists[0].ResourceID != 1 || !rep.Specialists[0].Bottleneck || rep.Specialists[0].UtilizationPct != 80.0 {
		t.Fatalf("expected Dr. Chau at 80%% bottleneck first, got %+v", rep.Specialists)
	}
	if rep.Specialists[1].UtilizationPct != 20.0 || rep.Specialists[1].Bottleneck {
		t.Fatalf("expected Dr. Huy at 20%% non-bottleneck, got %+v", rep.Specialists[1])
	}
	if rep.AvgSpecialistUtilPct != 50.0 {
		t.Fatalf("expected avg specialist util 50.0%%, got %.1f", rep.AvgSpecialistUtilPct)
	}
	if rep.Equipment[0].UtilizationPct != 100.0 || !rep.Equipment[0].Bottleneck {
		t.Fatalf("expected equipment capped at 100%% bottleneck, got %+v", rep.Equipment[0])
	}
}
