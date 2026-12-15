import { expect, test } from 'vitest'

import { nextOf, ownPath } from './next'

test('a path of this page is one with a single slash first', () => {
  expect(ownPath('/routes?zone=a')).toBe(true)
  for (const p of ['//evil.example/x', '/\\evil.example', 'https://evil.example/', 'routes', '']) expect(ownPath(p), p).toBe(false)
})

test('next is a path of this page other than the sign-in', () => {
  expect(nextOf('?next=%2Froutes')).toBe('/routes')
  expect(nextOf('?next=%2F%2Fevil.example')).toBe('/')
  expect(nextOf('?next=%2Fsignin')).toBe('/')
})
