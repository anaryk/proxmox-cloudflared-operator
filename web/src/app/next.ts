// nextOf is where to go after the sign-in: a path of this page, nothing else.
export function nextOf(search: string): string {
  const next = new URLSearchParams(search).get('next') ?? ''
  return ownPath(next) && !next.startsWith('/signin') ? next : '/'
}

// ownPath says whether path is a path of this page: one slash first, no
// second one or backslash after it, which a browser reads as another host.
export function ownPath(path: string): boolean {
  return path.startsWith('/') && !path.startsWith('//') && !path.startsWith('/\\')
}
