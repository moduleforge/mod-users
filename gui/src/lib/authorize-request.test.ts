import { describe, expect, test } from 'bun:test';
import { parseAuthorizeQuery } from './authorize-request';

const VALID = {
  client_id: 'app-todo',
  code_challenge: 'A'.repeat(43),
  code_challenge_method: 'S256',
  state: 'abc_DEF-123',
};

describe('parseAuthorizeQuery', () => {
  test('accepts a well-formed query and returns only the four fields', () => {
    expect(parseAuthorizeQuery({ ...VALID, extra: 'x' } as never)).toEqual({ ...VALID, code_challenge_method: 'S256' as const });
  });

  test.each([
    ['client_id', null],
    ['client_id', ''],
    ['client_id', '-x'],
    ['client_id', 'a/b'],
    ['client_id', 'a'.repeat(129)],
    ['code_challenge', 'A'.repeat(42)],
    ['code_challenge', `${'A'.repeat(42)}=`],
    ['code_challenge_method', 'plain'],
    ['code_challenge_method', 's256'],
    ['state', ''],
    ['state', 'a b'],
    ['state', 'a'.repeat(257)],
  ])('rejects %s = %p', (field, value) => {
    expect(parseAuthorizeQuery({ ...VALID, [field]: value })).toBeNull();
  });
});
