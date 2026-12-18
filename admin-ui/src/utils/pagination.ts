export const DEFAULT_PAGE_SIZE = 50
export const PAGE_SIZES = [20, DEFAULT_PAGE_SIZE, 100]

export function pageSizeFromQuery(value: unknown) {
  const size = Number(value)
  return PAGE_SIZES.includes(size) ? size : DEFAULT_PAGE_SIZE
}
