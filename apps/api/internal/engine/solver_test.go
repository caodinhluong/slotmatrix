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

	// Existing booking occupies 09:00..10:00 (45m treatment + 15m sterilization buffer) on PicoSure #1
	eqID := 10
	occupied := []ExistingReservation{
		{
			SpecialistID: 99, // someone else using the machine!
			RoomID:       99,
			EquipmentID:  &eqID,
			Occupied:     Interval{Start: day, End: day.Add(60 * time.Minute)},
		},
	}

	slots := FindAvailable3DSlots(day, dayEnd, 30, svc, specialists, rooms, equip, occupied, nil)

	// 09:00 and 09:30 MUST be blocked because PicoSure #1 is occupied until 10:00 (buffer included)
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
	if len(slots) != 3 { // 10:00, 10:30, 11:00 (11:30 + 45m > 12:00)
		t.Fatalf("expected 3 slots (10:00, 10:30, 11:00), got %d", len(slots))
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

	start := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	if !EligibleForPackageRefund(start, start.Add(-3*time.Hour)) {
		t.Fatal("expected >=2h early cancel to refund package session")
	}
	if EligibleForPackageRefund(start, start.Add(-45*time.Minute)) {
		t.Fatal("expected <2h late cancel to forfeit package session")
	}
}
