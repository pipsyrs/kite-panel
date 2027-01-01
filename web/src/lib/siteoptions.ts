import type { Site } from './types'

// Which settings make sense for a kind of website. The others are not shown.
type Kind = Pick<Site, 'type' | 'preset'>

/** Managed in the WordPress menu; its type, rewrite rules and folder are given. */
export const isWordPress = (s: Kind) => s.type === 'php' && s.preset === 'wordpress'

/** WordPress is updated from its own page, and a proxy has no files. */
export const usesGit = (s: Kind) => s.type !== 'compose' && s.type !== 'proxy' && !isWordPress(s)

/** Only code that receives uploads needs a limit for them. */
export const takesUploads = (s: Kind) => s.type !== 'static'

/** Docker in the website's terminal is for apps, not for files or WordPress. */
export const usesDocker = (s: Kind) => s.type !== 'static' && !isWordPress(s)
