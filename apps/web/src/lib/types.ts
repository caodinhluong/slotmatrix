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
