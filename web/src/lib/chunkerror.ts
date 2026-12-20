/** A page file that could not be loaded, in the words of Chrome, Firefox, Safari and Vite. */
export const isChunkError = (e: unknown) =>
  e instanceof Error && /dynamically imported module|importing a module script failed|unable to preload css/i.test(e.message)
