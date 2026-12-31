/** True only for an instance whose role is `standby`. */
export function isStandby(role: string | null | undefined): boolean {
  return role === 'standby'
}
