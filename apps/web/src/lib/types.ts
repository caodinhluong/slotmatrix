export type ClinicRole = "VIEWER" | "RECEPTIONIST" | "CLINIC_ADMIN";

export interface AuthUser {
  id: number;
  email: string;
  fullName: string;
  role: ClinicRole;
}

export interface AuthSession {
  token: string;
  user: AuthUser;
}

export interface Specialist {
  id: number;
  name: string;
  title: string;
  skillTags: string[];
  commissionRate: number;
  colorHex: string;
}

export interface Room {
  id: number;
  name: string;
  roomType: string;
  floor: string;
}

export interface Equipment {
  id: number;
  name: string;
  equipmentType: string;
  serialCode: string;
}

export interface ServiceItem {
  id: number;
  name: string;
  category: string;
  durationMinutes: number;
  bufferMinutes: number;
  requiredSkillTag: string;
  requiredRoomType: string;
  requiredEquipType: string;
  priceVnd: number;
}

export interface ResourcesResponse {
  specialists: Specialist[];
  rooms: Room[];
  equipment: Equipment[];
  services: ServiceItem[];
}

export interface AvailableSlot {
  startAt: string;
  endAt: string;
  bufferEndAt: string;
  specialistId: number;
  specialistName: string;
  roomId: number;
  roomName: string;
  equipmentId?: number;
  equipmentName?: string;
}

export interface BookingItem {
  id: number;
  bookingCode: string;
  customerName: string;
  customerPhone: string;
  consultantName: string;
  serviceId: number;
  serviceName: string;
  durationMinutes: number;
  bufferMinutes: number;
  specialistId: number;
  specialistName: string;
  specialistColor: string;
  roomId: number;
  roomName: string;
  equipmentId: number | null;
  equipmentName: string;
  packageId: number | null;
  startAt: string;
  endAt: string;
  bufferEndAt: string;
  sessionValueVnd: number;
  status: "CONFIRMED" | "COMPLETED" | "CANCELLED";
  notes: string;
}

export interface PackageItem {
  id: number;
  customerName: string;
  customerPhone: string;
  serviceId: number;
  serviceName: string;
  packageName: string;
  totalSessions: number;
  remainingSessions: number;
  pricePerSessionVnd: number;
  ledger: Array<{
    id: number;
    delta: number;
    reason: string;
    balanceAfter: number;
    createdAt: string;
  }>;
}

export interface CommissionsResponse {
  summary: Array<{
    recipientName: string;
    recipientRole: "SPECIALIST" | "CONSULTANT";
    entriesCount: number;
    totalVnd: number;
  }>;
  entries: Array<{
    id: number;
    bookingCode: string;
    recipientName: string;
    recipientRole: "SPECIALIST" | "CONSULTANT";
    baseValueVnd: number;
    rate: number;
    amountVnd: number;
    createdAt: string;
  }>;
}

export interface WaitlistEntry {
  id: number;
  customerName: string;
  customerPhone: string;
  serviceId: number;
  serviceName: string;
  preferredDate: string;
  preferredWindow: string;
  notes: string;
  status: "WAITING" | "BOOKED" | "CANCELLED";
  createdAt: string;
}

export interface WaitlistMatch {
  id: number;
  customerName: string;
  customerPhone: string;
  preferredWindow: string;
}

export interface ResourceUtilizationMetric {
  resourceId: number;
  resourceName: string;
  category: "SPECIALIST" | "ROOM" | "EQUIPMENT";
  bookingsCount: number;
  treatmentMinutes: number;
  bufferMinutes: number;
  occupiedMinutes: number;
  capacityMinutes: number;
  utilizationPct: number;
  revenueVnd: number;
  bottleneck: boolean;
}

export interface UtilizationReport {
  date: string;
  businessDayMinutes: number;
  activeBookingsCount: number;
  completedCount: number;
  cancelledCount: number;
  totalRevenueVnd: number;
  avgSpecialistUtilPct: number;
  avgRoomUtilPct: number;
  avgEquipmentUtilPct: number;
  specialists: ResourceUtilizationMetric[];
  rooms: ResourceUtilizationMetric[];
  equipment: ResourceUtilizationMetric[];
}

export interface AuditLogItem {
  id: number;
  actorEmail: string;
  actorRole: string;
  action: string;
  entityId: string;
  summary: string;
  createdAt: string;
}

export interface RaceTestResult {
  concurrency: number;
  bypassRedisLock: boolean;
  winners: number;
  winnerBookingCodes: string[];
  blockedByRedisLock: number;
  blockedByPostgresGist: number;
  otherErrors: number;
  doubleBookingsPrevented: number;
  elapsedMs: number;
}
