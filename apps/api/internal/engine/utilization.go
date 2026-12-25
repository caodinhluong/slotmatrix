package engine

import (
	"math"
	"sort"
)

type UtilizationBooking struct {
	SpecialistID    int
	RoomID          int
	EquipmentID     *int
	DurationMinutes int
	BufferMinutes   int
	SessionValueVND int64
	Status          string // CONFIRMED, COMPLETED, CANCELLED
}

type ResourceUtilizationMetric struct {
	ResourceID       int     `json:"resourceId"`
	ResourceName     string  `json:"resourceName"`
	Category         string  `json:"category"` // SPECIALIST, ROOM, EQUIPMENT
	BookingsCount    int     `json:"bookingsCount"`
	TreatmentMinutes int     `json:"treatmentMinutes"`
	BufferMinutes    int     `json:"bufferMinutes"`
	OccupiedMinutes  int     `json:"occupiedMinutes"`
	CapacityMinutes  int     `json:"capacityMinutes"`
	UtilizationPct   float64 `json:"utilizationPct"`
	RevenueVND       int64   `json:"revenueVnd"`
	Bottleneck       bool    `json:"bottleneck"`
}

type UtilizationReport struct {
	Date                 string                      `json:"date"`
	BusinessDayMinutes   int                         `json:"businessDayMinutes"`
	ActiveBookingsCount  int                         `json:"activeBookingsCount"`
	CompletedCount       int                         `json:"completedCount"`
	CancelledCount       int                         `json:"cancelledCount"`
	TotalRevenueVND      int64                       `json:"totalRevenueVnd"`
	AvgSpecialistUtilPct float64                     `json:"avgSpecialistUtilPct"`
	AvgRoomUtilPct       float64                     `json:"avgRoomUtilPct"`
	AvgEquipmentUtilPct  float64                     `json:"avgEquipmentUtilPct"`
	Specialists          []ResourceUtilizationMetric `json:"specialists"`
	Rooms                []ResourceUtilizationMetric `json:"rooms"`
	Equipment            []ResourceUtilizationMetric `json:"equipment"`
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// ComputeUtilization computes daily utilization %, sterilization buffer overhead,
// bottleneck alerts (>=70% occupied), and revenue rollups across all 3 resource dimensions.
func ComputeUtilization(
	date string,
	businessDayMinutes int,
	specialists []SpecialistCandidate,
	rooms []RoomCandidate,
	equipment []EquipmentCandidate,
	bookings []UtilizationBooking,
) UtilizationReport {
	if businessDayMinutes <= 0 {
		businessDayMinutes = 600 // 09:00..19:00 UTC
	}

	specMap := make(map[int]*ResourceUtilizationMetric, len(specialists))
	for _, s := range specialists {
		specMap[s.ID] = &ResourceUtilizationMetric{
			ResourceID:      s.ID,
			ResourceName:    s.Name,
			Category:        "SPECIALIST",
			CapacityMinutes: businessDayMinutes,
		}
	}
	roomMap := make(map[int]*ResourceUtilizationMetric, len(rooms))
	for _, r := range rooms {
		roomMap[r.ID] = &ResourceUtilizationMetric{
			ResourceID:      r.ID,
			ResourceName:    r.Name,
			Category:        "ROOM",
			CapacityMinutes: businessDayMinutes,
		}
	}
	equipMap := make(map[int]*ResourceUtilizationMetric, len(equipment))
	for _, e := range equipment {
		equipMap[e.ID] = &ResourceUtilizationMetric{
			ResourceID:      e.ID,
			ResourceName:    e.Name,
			Category:        "EQUIPMENT",
			CapacityMinutes: businessDayMinutes,
		}
	}

	var activeCount, completedCount, cancelledCount int
	var totalRev int64

	apply := func(m *ResourceUtilizationMetric, b UtilizationBooking) {
		if m == nil {
			return
		}
		m.BookingsCount++
		m.TreatmentMinutes += b.DurationMinutes
		m.BufferMinutes += b.BufferMinutes
		m.OccupiedMinutes += b.DurationMinutes + b.BufferMinutes
		m.RevenueVND += b.SessionValueVND
	}

	for _, b := range bookings {
		if b.Status == "CANCELLED" {
			cancelledCount++
			continue
		}
		activeCount++
		if b.Status == "COMPLETED" {
			completedCount++
		}
		totalRev += b.SessionValueVND

		apply(specMap[b.SpecialistID], b)
		apply(roomMap[b.RoomID], b)
		if b.EquipmentID != nil {
			apply(equipMap[*b.EquipmentID], b)
		}
	}

	finalize := func(src map[int]*ResourceUtilizationMetric) ([]ResourceUtilizationMetric, float64) {
		out := make([]ResourceUtilizationMetric, 0, len(src))
		var sumPct float64
		for _, m := range src {
			pct := round1((float64(m.OccupiedMinutes) / float64(m.CapacityMinutes)) * 100.0)
			if pct > 100.0 {
				pct = 100.0
			}
			m.UtilizationPct = pct
			m.Bottleneck = pct >= 70.0
			sumPct += pct
			out = append(out, *m)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].UtilizationPct != out[j].UtilizationPct {
				return out[i].UtilizationPct > out[j].UtilizationPct
			}
			return out[i].ResourceID < out[j].ResourceID
		})
		avg := 0.0
		if len(out) > 0 {
			avg = round1(sumPct / float64(len(out)))
		}
		return out, avg
	}

	specList, specAvg := finalize(specMap)
	roomList, roomAvg := finalize(roomMap)
	equipList, equipAvg := finalize(equipMap)

	return UtilizationReport{
		Date:                 date,
		BusinessDayMinutes:   businessDayMinutes,
		ActiveBookingsCount:  activeCount,
		CompletedCount:       completedCount,
		CancelledCount:       cancelledCount,
		TotalRevenueVND:      totalRev,
		AvgSpecialistUtilPct: specAvg,
		AvgRoomUtilPct:       roomAvg,
		AvgEquipmentUtilPct:  equipAvg,
		Specialists:          specList,
		Rooms:                roomList,
		Equipment:            equipList,
	}
}
