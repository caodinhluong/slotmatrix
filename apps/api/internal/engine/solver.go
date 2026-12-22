package engine

import (
	"math"
	"sort"
	"time"
)

type Interval struct {
	Start time.Time
	End   time.Time
}

type SpecialistCandidate struct {
	ID             int
	Name           string
	SkillTags      []string
	CommissionRate float64
}

type RoomCandidate struct {
	ID       int
	Name     string
	RoomType string
}

type EquipmentCandidate struct {
	ID            int
	Name          string
	EquipmentType string
}

type ServiceSpec struct {
	ID                int
	Name              string
	DurationMinutes   int
	BufferMinutes     int
	RequiredSkillTag  string
	RequiredRoomType  string
	RequiredEquipType string // empty if no machine required
	PriceVND          int64
}

type ExistingReservation struct {
	SpecialistID int
	RoomID       int
	EquipmentID  *int
	Occupied     Interval // [start, end + buffer)
}

type AvailableSlot struct {
	StartAt       time.Time `json:"startAt"`
	EndAt         time.Time `json:"endAt"`
	BufferEndAt   time.Time `json:"bufferEndAt"`
	SpecialistID  int       `json:"specialistId"`
	Specialist    string    `json:"specialistName"`
	RoomID        int       `json:"roomId"`
	Room          string    `json:"roomName"`
	EquipmentID   *int      `json:"equipmentId,omitempty"`
	EquipmentName string    `json:"equipmentName,omitempty"`
}

func Overlaps(a, b Interval) bool {
	return a.Start.Before(b.End) && b.Start.Before(a.End)
}

func hasTag(tags []string, want string) bool {
	if want == "" {
		return true
	}
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

// FindAvailable3DSlots solves the 3-dimensional intersection (Time x Qualified Specialist x Compatible Room x Required Equipment)
// across business hours [dayStart, dayEnd) in stepMinutes increments, respecting mandatory sterilization turnover buffers.
func FindAvailable3DSlots(
	dayStart time.Time,
	dayEnd time.Time,
	stepMinutes int,
	svc ServiceSpec,
	specialists []SpecialistCandidate,
	rooms []RoomCandidate,
	equipments []EquipmentCandidate,
	occupied []ExistingReservation,
	filterSpecialistID *int,
) []AvailableSlot {
	if stepMinutes <= 0 {
		stepMinutes = 30
	}

	var qualSpecs []SpecialistCandidate
	for _, s := range specialists {
		if filterSpecialistID != nil && s.ID != *filterSpecialistID {
			continue
		}
		if hasTag(s.SkillTags, svc.RequiredSkillTag) {
			qualSpecs = append(qualSpecs, s)
		}
	}

	var qualRooms []RoomCandidate
	for _, r := range rooms {
		if svc.RequiredRoomType == "" || r.RoomType == svc.RequiredRoomType {
			qualRooms = append(qualRooms, r)
		}
	}

	var qualEquip []EquipmentCandidate
	needsEquip := svc.RequiredEquipType != ""
	if needsEquip {
		for _, eq := range equipments {
			if eq.EquipmentType == svc.RequiredEquipType {
				qualEquip = append(qualEquip, eq)
			}
		}
	}

	if len(qualSpecs) == 0 || len(qualRooms) == 0 || (needsEquip && len(qualEquip) == 0) {
		return []AvailableSlot{}
	}

	specBusy := map[int][]Interval{}
	roomBusy := map[int][]Interval{}
	equipBusy := map[int][]Interval{}
	for _, r := range occupied {
		specBusy[r.SpecialistID] = append(specBusy[r.SpecialistID], r.Occupied)
		roomBusy[r.RoomID] = append(roomBusy[r.RoomID], r.Occupied)
		if r.EquipmentID != nil {
			equipBusy[*r.EquipmentID] = append(equipBusy[*r.EquipmentID], r.Occupied)
		}
	}

	isFree := func(busy []Interval, cand Interval) bool {
		for _, b := range busy {
			if Overlaps(b, cand) {
				return false
			}
		}
		return true
	}

	totalDur := time.Duration(svc.DurationMinutes) * time.Minute
	totalWithBuf := time.Duration(svc.DurationMinutes+svc.BufferMinutes) * time.Minute
	step := time.Duration(stepMinutes) * time.Minute

	results := make([]AvailableSlot, 0)
	for cursor := dayStart; !cursor.Add(totalDur).After(dayEnd); cursor = cursor.Add(step) {
		candRange := Interval{Start: cursor, End: cursor.Add(totalWithBuf)}

		// Pick first free compatible room and equipment for this timeslot per qualified specialist
		var freeRoom *RoomCandidate
		for i := range qualRooms {
			if isFree(roomBusy[qualRooms[i].ID], candRange) {
				freeRoom = &qualRooms[i]
				break
			}
		}
		if freeRoom == nil {
			continue
		}

		var freeEquip *EquipmentCandidate
		if needsEquip {
			for i := range qualEquip {
				if isFree(equipBusy[qualEquip[i].ID], candRange) {
					freeEquip = &qualEquip[i]
					break
				}
			}
			if freeEquip == nil {
				continue
			}
		}

		for _, sp := range qualSpecs {
			if !isFree(specBusy[sp.ID], candRange) {
				continue
			}
			slot := AvailableSlot{
				StartAt:      cursor,
				EndAt:        cursor.Add(totalDur),
				BufferEndAt:  cursor.Add(totalWithBuf),
				SpecialistID: sp.ID,
				Specialist:   sp.Name,
				RoomID:       freeRoom.ID,
				Room:         freeRoom.Name,
			}
			if freeEquip != nil {
				eqID := freeEquip.ID
				slot.EquipmentID = &eqID
				slot.EquipmentName = freeEquip.Name
			}
			results = append(results, slot)
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if !results[i].StartAt.Equal(results[j].StartAt) {
			return results[i].StartAt.Before(results[j].StartAt)
		}
		return results[i].SpecialistID < results[j].SpecialistID
	})

	return results
}

type CommissionBreakdown struct {
	BaseSessionValueVND int64
	SpecialistAmountVND int64
	ConsultantAmountVND int64
}

// ComputeCommissions calculates separated immutable specialist execution commission and optional consultant referral commission.
// For package redemptions, baseValue is the amortized per-session price from the purchased package rather than current retail price.
func ComputeCommissions(baseSessionValueVND int64, specialistRate float64, hasConsultant bool) CommissionBreakdown {
	if baseSessionValueVND < 0 {
		baseSessionValueVND = 0
	}
	specAmt := int64(math.Round(float64(baseSessionValueVND) * specialistRate))
	var consAmt int64
	if hasConsultant {
		consAmt = int64(math.Round(float64(baseSessionValueVND) * 0.05))
	}
	return CommissionBreakdown{
		BaseSessionValueVND: baseSessionValueVND,
		SpecialistAmountVND: specAmt,
		ConsultantAmountVND: consAmt,
	}
}

// EligibleForPackageRefund enforces cancellation refund policy: >= 120 minutes before appointment start.
func EligibleForPackageRefund(startAt time.Time, cancelledAt time.Time) bool {
	return startAt.Sub(cancelledAt) >= 2*time.Hour
}
