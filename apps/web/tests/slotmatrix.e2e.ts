import { expect, test } from "@playwright/test";

test.describe.serial("SlotMatrix v2.0 Full-Stack 3D Booking E2E Journeys", () => {
  test("Journey 1: Viewer RBAC locks, Switch Role to Clinic Admin, and LIVE SSE stream", async ({
    page,
  }) => {
    await page.goto("/");
    await page.getByTestId("demo-login-viewer").click();

    await expect(page.getByTestId("active-role")).toHaveText("VIEWER");
    await expect(page.getByTestId("sse-status")).toContainText("LIVE SSE");
    await expect(page.getByTestId("viewer-readonly-notice")).toBeVisible();
    await expect(page.getByTestId("slot-card-0")).toBeDisabled();

    // Viewer cannot run race stress test
    await page.getByTestId("tab-race").click();
    await expect(page.getByTestId("race-admin-locked")).toBeVisible();

    // Switch Role to Clinic Admin
    await page.getByTestId("logout-btn").click();
    await page.getByTestId("demo-login-admin").click();

    await expect(page.getByTestId("active-role")).toHaveText("CLINIC_ADMIN");
    await expect(page.getByTestId("sse-status")).toContainText("LIVE SSE");
  });

  test("Journey 2: Waitlist -> Book 3D Slot -> Atomic Reschedule -> Complete & Commission -> Package Sale -> Cancel Auto-Match", async ({
    page,
  }) => {
    await page.goto("/");
    await page.getByTestId("demo-login-admin").click();
    await expect(page.getByTestId("active-role")).toHaveText("CLINIC_ADMIN");

    // 1. Add VIP patient to waitlist for Service #1
    await page.getByTestId("tab-waitlist").click();
    await page.getByTestId("input-wl-name").fill("Nguyen Minh Thu (E2E)");
    await page.getByTestId("btn-add-waitlist").click();
    await expect(page.getByTestId("waitlist-list")).toContainText("Nguyen Minh Thu (E2E)");

    // 2. Book an available 3D slot on Service #1 (PicoSure Laser)
    await page.getByTestId("tab-matrix").click();
    await page.getByTestId("input-booking-customer").fill("Le Hoang Minh E2E");
    await expect(page.getByTestId("slot-card-0")).toBeEnabled();
    await page.getByTestId("slot-card-0").click();

    await expect(page.getByTestId("status-banner")).toContainText("Booked SM-");
    const bannerText = (await page.getByTestId("status-banner").textContent()) || "";
    const match = bannerText.match(/SM-\d{4}-\d{4}/);
    expect(match).toBeTruthy();
    const bookingCode = match![0];

    // 3. Select the newly booked block -> Atomic Reschedule to 17:30 UTC
    await page.getByTestId(`booking-block-${bookingCode}`).first().click();
    await expect(page.getByTestId("selected-booking-code")).toHaveText(bookingCode);
    await page.getByTestId("select-reschedule-time").selectOption("17:30");
    await page.getByTestId("btn-reschedule-booking").click();
    await expect(page.getByTestId("status-banner")).toContainText(
      `Atomically rescheduled ${bookingCode} to 17:30 UTC`
    );

    // 4. Complete the rescheduled booking -> Verify immutable commission ledger posting
    await page.getByTestId(`booking-block-${bookingCode}`).first().click();
    await page.getByTestId("btn-complete-booking").click();
    await expect(page.getByTestId("status-banner")).toContainText(
      "Posted immutable commission ledger"
    );

    // 5. Ledgers tab: verify commission entry & sell new multi-session package
    await page.getByTestId("tab-ledgers").click();
    await expect(page.getByTestId("commissions-panel")).toContainText(bookingCode);
    await page.getByTestId("input-pkg-customer").fill("Tran Bao Ngoc E2E");
    await page.getByTestId("input-pkg-name").fill("5-Session PicoSure VIP E2E");
    await page.getByTestId("btn-create-package").click();
    await expect(page.getByTestId("packages-panel")).toContainText("5-Session PicoSure VIP E2E");

    // 6. Cancel seeded CONFIRMED Laser booking SM-SEED-004 -> triggers Waitlist auto-match!
    await page.getByTestId("tab-matrix").click();
    await page.getByTestId("booking-block-SM-SEED-004").first().click();
    await page.getByTestId("btn-cancel-booking").click();
    await expect(page.getByTestId("status-banner")).toContainText("Waitlist auto-match:");
  });

  test("Journey 3: Live 20-Goroutine Race Test (Redis Lua + PG btree_gist) -> Utilization Analytics & Audit Trail", async ({
    page,
  }) => {
    await page.goto("/");
    await page.getByTestId("demo-login-admin").click();
    await expect(page.getByTestId("active-role")).toHaveText("CLINIC_ADMIN");

    // Fire 20 simultaneous goroutines at 16:00 UTC
    await page.getByTestId("tab-race").click();
    await page.getByTestId("select-race-hour").selectOption("16:00");
    await page.getByTestId("btn-run-race").click();

    await expect(page.getByTestId("race-result-panel")).toBeVisible();
    await expect(page.getByTestId("race-winners")).toHaveText("1");
    await expect(page.getByTestId("race-prevented")).toHaveText("19/20");

    // Verify Utilization Analytics & Governance Audit Trail
    await page.getByTestId("tab-analytics").click();
    await expect(page.getByTestId("utilization-grid")).toContainText("Dr. Nguyen Minh Chau");
    await expect(page.getByTestId("utilization-grid")).toContainText("PicoSure Pro Laser #1");
    await expect(page.getByTestId("audit-log-list")).toContainText("RACE_TEST_EXECUTED");
    await expect(page.getByTestId("audit-log-list")).toContainText("BOOKING_RESCHEDULED");
    await expect(page.getByTestId("audit-log-list")).toContainText("BOOKING_COMPLETED");
    await expect(page.getByTestId("audit-log-list")).toContainText("PACKAGE_CREATED");
    await expect(page.getByTestId("audit-log-list")).toContainText("BOOKING_CANCELLED");
  });
});
