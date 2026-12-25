package csvx

import (
	"strings"
	"testing"
	"time"
)

func TestEscapeCell_RFC4180AndFormulaInjectionGuard(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Normal Clinic", "Normal Clinic"},
		{"Room, VIP", `"Room, VIP"`},
		{`Dr. "Chau"`, `"Dr. ""Chau"""`},
		{"=CMD|' /C calc'!A0", "'=CMD|' /C calc'!A0"},
		{"+SUM(A1:A2)", "'+SUM(A1:A2)"},
		{`@HYPERLINK("http://evil")`, `"'@HYPERLINK(""http://evil"")"`},
		{"-12.5", "-12.5"},
		{"-CMD()", "'-CMD()"},
	}
	for _, tc := range cases {
		if got := EscapeCell(tc.in); got != tc.want {
			t.Fatalf("EscapeCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestExportBookingsAndCommissionsCSV(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	bookingsCSV := ExportBookingsCSV([]BookingRow{
		{
			BookingCode:     "SM-1225-1001",
			CustomerName:    "=HYPERLINK(\"bad\")",
			ServiceName:     "PicoSure, Pro",
			SpecialistName:  "Dr. Chau",
			RoomName:        "VIP Suite 01",
			EquipmentName:   "PicoSure #1",
			StartAt:         t0,
			EndAt:           t0.Add(45 * time.Minute),
			BufferEndAt:     t0.Add(60 * time.Minute),
			SessionValueVND: 3200000,
			Status:          "CONFIRMED",
		},
	})
	if !strings.Contains(bookingsCSV, "booking_code,customer_name,service_name") {
		t.Fatal("missing bookings CSV header")
	}
	if !strings.Contains(bookingsCSV, `"'=HYPERLINK(""bad"")"`) {
		t.Fatalf("expected formula-neutralized customer name, got: %s", bookingsCSV)
	}
	if !strings.Contains(bookingsCSV, `"PicoSure, Pro"`) {
		t.Fatalf("expected RFC 4180 quoted service name, got: %s", bookingsCSV)
	}

	commCSV := ExportCommissionsCSV([]CommissionRow{
		{
			BookingCode:   "SM-1225-1001",
			RecipientName: "Dr. Chau",
			RecipientRole: "SPECIALIST",
			BaseValueVND:  2400000,
			Rate:          0.25,
			AmountVND:     600000,
			CreatedAt:     t0,
		},
	})
	if !strings.Contains(commCSV, "booking_code,recipient_name,recipient_role,base_value_vnd,rate_pct,amount_vnd") {
		t.Fatal("missing commissions CSV header")
	}
	if !strings.Contains(commCSV, "25.0,600000") {
		t.Fatalf("expected formatted rate and amount, got: %s", commCSV)
	}
}
