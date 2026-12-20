/** File permissions in octal: 3 digits, or 4 when a setuid, setgid or sticky bit is set. */
export const modeOK = (mode: string) => /^[0-7]{3,4}$/.test(mode)

/** "0755" -> "755"; special bits are kept, so "2775" stays. */
export const shortMode = (mode: string) => mode.replace(/^0+(?=[0-7]{3}$)/, '')

/** The rwx digits of owner, group and others. */
const digits = (mode: string) => (modeOK(mode) ? mode.slice(-3) : '000').split('').map(Number)

export const hasBit = (mode: string, who: number, bit: number) => (digits(mode)[who] & bit) !== 0

export function flipBit(mode: string, who: number, bit: number): string {
  const d = digits(mode)
  d[who] ^= bit
  return (modeOK(mode) ? mode.slice(0, -3) : '') + d.join('')
}
