#!/usr/bin/env node
// Self-contained test for the split-token boundary rule in mint-testnut.js.
// No framework: the repo has only Playwright, and adding a runner for one pure
// function is more machinery than the function is worth. Run directly:
//   node scripts/test/split-token.test.js
'use strict';

const assert = require('assert');
const { splitToken } = require('../mint-testnut.js');

let failed = 0;
function test(name, fn) {
  try {
    fn();
    console.log('ok   ' + name);
  } catch (e) {
    console.error('FAIL ' + name + '\n     ' + e.message);
    failed++;
  }
}

// A base64url alphabet string of the given length, no padding.
function payload(n) {
  const A = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
  let s = '';
  for (let i = 0; i < n; i++) s += A[i % 64];
  return s;
}

// The defect: a 200-byte cut puts 194 base64 chars in the password, and
// 194 % 4 == 2, so the password half ends mid-quantum. The daemon then rejects
// the reassembled token:
//   Reject: cashu decode failed: V4 base64 decode error: illegal base64 data ...
test('password half is quantum-aligned for a 366-byte token', () => {
  const token = 'cashuB' + payload(360); // 366 bytes
  assert.strictEqual(token.length, 366);
  const { password, identity } = splitToken(token, 200);
  assert.strictEqual(password + identity, token, 'split must be lossless');
  const body = password.slice('cashuB'.length);
  assert.strictEqual(body.length % 4, 0,
    `password half is ${body.length} base64 chars; ${body.length}%4=${body.length % 4}`);
});

// Alignment must hold across the range of real token lengths, not just one.
test('password half stays aligned across 300..500 byte tokens', () => {
  for (let total = 300; total <= 500; total += 2) {
    const base = total - 6;
    if (base % 4 !== 0) continue; // keep the fixture a well-formed token
    const token = 'cashuB' + payload(base);
    assert.strictEqual(token.length, total);
    const { password, identity } = splitToken(token, 200);
    assert.strictEqual(password + identity, token, `lossless at ${total}`);
    const body = password.slice('cashuB'.length);
    assert.strictEqual(body.length % 4, 0, `unaligned at total=${total}`);
  }
});

// Both halves must fit a RADIUS string attribute (RFC 2865, 253 octets).
test('both halves fit the RADIUS attribute limit', () => {
  for (let total = 300; total <= 500; total += 2) {
    const base = total - 6;
    if (base % 4 !== 0) continue;
    const token = 'cashuB' + payload(base);
    const { password, identity } = splitToken(token, 200);
    assert.ok(password.length <= 253, `password ${password.length} > 253 at total=${total}`);
    assert.ok(identity.length <= 253, `identity ${identity.length} > 253 at total=${total}`);
  }
});

// A token that already fits one field must not be split at all — the caller
// relies on an empty identity to mean "single field".
test('short token is not split', () => {
  const token = 'cashuB' + payload(120);
  const { password, identity } = splitToken(token, 200);
  assert.strictEqual(password, token);
  assert.strictEqual(identity, '');
});

if (failed) {
  console.error(`\n${failed} test(s) failed`);
  process.exit(1);
}
console.log('\nall split-token tests passed');
