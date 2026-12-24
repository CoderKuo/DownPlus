// Only the short ASCII pairing URL is encoded here. Version 4-M is 33×33,
// with two blocks of 32 data bytes plus 18 Reed–Solomon check bytes each.
const side = 33
const quiet = 4

function multiply(x: number, y: number) {
  let product = 0
  for (; y; y >>>= 1) {
    if (y & 1) product ^= x
    x <<= 1
    if (x & 256) x ^= 0x11d
  }
  return product
}

function parity(block: number[]) {
  let generator = [1]
  for (let k = 0, root = 1; k < 18; k++, root = multiply(root, 2)) {
    const next = [...generator, 0]
    generator.forEach((value, i) => { next[i + 1] = next[i + 1]! ^ multiply(value, root) })
    generator = next
  }
  const result = [...block, ...Array<number>(18).fill(0)]
  for (let i = 0; i < block.length; i++) {
    const factor = result[i]!
    generator.forEach((value, j) => { result[i + j] = result[i + j]! ^ multiply(value, factor) })
  }
  return result.slice(block.length)
}

function codewords(url: string) {
  const bytes = new TextEncoder().encode(url)
  if (bytes.length > 62) throw new RangeError('Invalid pairing URL length')
  // Byte-mode indicator, 8-bit length, data, four zero terminator bits.
  const data = [0x40 | bytes.length >>> 4]
  let carry = (bytes.length & 15) << 4
  for (const byte of bytes) {
    data.push(carry | byte >>> 4)
    carry = (byte & 15) << 4
  }
  data.push(carry)
  for (let pad = 0; data.length < 64; pad++) data.push(pad % 2 ? 0x11 : 0xec)
  const left = data.slice(0, 32), right = data.slice(32)
  const a = left.concat(parity(left)), b = right.concat(parity(right))
  return a.flatMap((value, i) => [value, b[i]!])
}

export function pairingQR(url: string): boolean[][] {
  const words = codewords(url)
  const cells = Array.from({ length: side }, () => Array<boolean | undefined>(side).fill(undefined))
  function set(x: number, y: number, dark: boolean) {
    if (x >= 0 && y >= 0 && x < side && y < side) cells[y]![x] = dark
  }
  for (let i = 0; i < side; i++) {
    set(i, 6, i % 2 === 0)
    set(6, i, i % 2 === 0)
  }
  function square(cx: number, cy: number, radius: number) {
    for (let y = -radius; y <= radius; y++) {
      for (let x = -radius; x <= radius; x++) {
        const d = Math.max(Math.abs(x), Math.abs(y))
        set(cx + x, cy + y, radius === 4 ? d !== 2 && d !== 4 : d !== 1)
      }
    }
  }
  square(3, 3, 4)
  square(29, 3, 4)
  square(3, 29, 4)
  square(26, 26, 2)

  // Both copies of the format bits for level M, mask 0 (x+y even).
  for (let i = 0; i < 15; i++) {
    const bit = Boolean(0x5412 & (1 << i))
    if (i < 8) set(8, i < 6 ? i : i + 1, bit)
    else set(i === 8 ? 7 : 14 - i, 8, bit)
    if (i < 8) set(side - 1 - i, 8, bit)
    else set(8, side - 15 + i, bit)
  }
  set(8, side - 8, true)
  let cursor = 0, up = true
  for (let right = side - 1; right > 0; right -= 2) {
    if (right === 6) right--
    for (let j = 0; j < side; j++) {
      const y = up ? side - 1 - j : j
      for (const x of [right, right - 1]) {
        if (cells[y]![x] !== undefined) continue
        const bit = ((words[cursor >>> 3] ?? 0) >>> (7 - cursor % 8)) & 1
        set(x, y, Boolean(bit) !== ((x + y) % 2 === 0))
        cursor++
      }
    }
    up = !up
  }
  // Keep a real four-module white quiet zone even in the dark theme.
  const size = side + quiet * 2
  return Array.from({ length: size }, (_, y) =>
    Array.from({ length: size }, (_, x) => cells[y - quiet]?.[x - quiet] ?? false))
}
