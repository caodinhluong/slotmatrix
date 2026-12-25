package csvx

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// EscapeCell formats a string according to RFC 4180 while neutralizing spreadsheet
// formula-injection prefixes (=, +, @, tab, CR, or non-numeric leading -).
func EscapeCell(raw string) string {
	s := raw
	if len(s) > 0 {
		first := s[0]
		formulaRisk := first == '=' || first == '+' || first == '@' || first == '\t' || first == '\r'
		if first == '-' {
			if _, err := strconv.ParseFloat(s, 64); err != nil {
				formulaRisk = true
			}
		}
		if formulaRisk {
			s = "'" + s
		}
	}
	if strings.ContainsAny(s, ",\"\n\r") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

type BookingRow struct {
	BookingCode     string
	CustomerName    string
	ServiceName     string
	SpecialistName  string
	RoomName        string
	EquipmentName   string
	StartAt         time.Time
	EndAt           time.Time
	BufferEndAt     time.Time
	SessionValueVND int64
	Status          string
}

func ExportBookingsCSV(rows []BookingRow) string {
	var b strings.Builder
	b.WriteString("booking_code,customer_name,service_name,specialist_name,room_name,equipment_name,start_at_utc,end_at_utc,buffer_end_utc,session_value_vnd,status\n")
	for _, r := range rows {
		cols := []string{
			EscapeCell(r.BookingCode),
			EscapeCell(r.CustomerName),
			EscapeCell(r.ServiceName),
			EscapeCell(r.SpecialistName),
			EscapeCell(r.RoomName),
			EscapeCell(r.EquipmentName),
			EscapeCell(r.StartAt.UTC().Format(time.RFC3339)),
			EscapeCell(r.EndAt.UTC().Format(time.RFC3339)),
			EscapeCell(r.BufferEndAt.UTC().Format(time.RFC3339)),
			strconv.FormatInt(r.SessionValueVND, 10),
			EscapeCell(r.Status),
		}
		b.WriteString(strings.Join(cols, ","))
		b.WriteByte('\n')
	}
	return b.String()
}

type CommissionRow struct {
	BookingCode   string
	RecipientName string
	RecipientRole string
	BaseValueVND  int64
	Rate          float64
	AmountVND     int64
	CreatedAt     time.Time
}

func ExportCommissionsCSV(rows []CommissionRow) string {
	var b strings.Builder
	b.WriteString("booking_code,recipient_name,recipient_role,base_value_vnd,rate_pct,amount_vnd,created_at_utc\n")
	for _, r := range rows {
		cols := []string{
			EscapeCell(r.BookingCode),
			EscapeCell(r.RecipientName),
			EscapeCell(r.RecipientRole),
			strconv.FormatInt(r.BaseValueVND, 10),
			fmt.Sprintf("%.1f", r.Rate*100),
			strconv.FormatInt(r.AmountVND, 10),
			EscapeCell(r.CreatedAt.UTC().Format(time.RFC3339)),
		}
		b.WriteString(strings.Join(cols, ","))
		b.WriteByte('\n')
	}
	return b.String()
}
