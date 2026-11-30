#!/usr/bin/env node
// mint-testnut.js — Mint a fresh Cashu test token for CI testing
//
// Basic usage (prints token to stdout):
//   node mint-testnut.js
//   node mint-testnut.js 16          # specify amount in sats
//
// No-DLEQ mode (230-byte tokens that fit in single RADIUS attribute):
//   node mint-testnut.js --no-dleq
//   node mint-testnut.js --no-dleq 8
//
// Write eapol_test config (auto-detects single-field vs split):
//   node mint-testnut.js --write-eapol-config /tmp/eapol.conf
//   node mint-testnut.js --no-dleq --write-eapol-config /tmp/eapol.conf
//   node mint-testnut.js --token-in-username --write-eapol-config /tmp/eapol.conf
//
// Write config from an existing token (no minting):
//   node mint-testnut.js --token "cashuB..." --write-eapol-config /tmp/eapol.conf

const fs = require('fs');
const path = require('path');

const MINT_URL = 'https://testnut.cashu.exchange';
const RADIUS_ATTR_LIMIT = 253;
// Target password length when splitting. Not exact — see splitToken().
const TOKEN_SPLIT_LEN = 200;

// Cashu V4 tokens are "cashuB" + standard base64. A split must land on a base64
// quantum boundary relative to the payload, or the password half ends mid-quantum
// and is not decodable base64 on its own.
const CASHU_PREFIX_LEN = 'cashuB'.length;
const BASE64_QUANTUM = 4;

// splitToken splits a Cashu token across the RADIUS password and User-Name
// attributes so that password + identity === token and both halves fit a RADIUS
// string attribute (RFC 2865: 253 octets).
//
// The password half must ALSO be self-consistent base64 after its prefix, so the
// cut has to be aligned to BASE64_QUANTUM. Cutting at a flat 200 does not work:
// 200 - 6 = 194, and 194 % 4 === 2, so the password ends mid-quantum. The daemon
// then rejects the reassembled token with
//   V4 base64 decode error: illegal base64 data at input byte 196
// which, from an operator's seat, looks like the mint issued a bad token.
//
// A token that already fits one attribute is returned unsplit with an empty
// identity, so callers can detect the single-field case.
function splitToken(token, targetLen = TOKEN_SPLIT_LEN) {
  if (token.length <= RADIUS_ATTR_LIMIT) {
    return { password: token, identity: '' };
  }
  const prefix = token.startsWith('cashuB') || token.startsWith('cashuA') ? CASHU_PREFIX_LEN : 0;

  // Every cut must satisfy BOTH attribute limits, so the feasible window is
  // [token.length - 253, 253]. Searching downward from the target alone is not
  // enough: for a 454-byte token the window starts at 201, and 201 is not
  // aligned, so a downward search finds nothing and the tail overflows to 254.
  // Prefer the aligned point closest to the target.
  const lo = Math.max(prefix + BASE64_QUANTUM, token.length - RADIUS_ATTR_LIMIT);
  const hi = Math.min(RADIUS_ATTR_LIMIT, token.length - 1);
  let cut = -1;
  let bestDist = Infinity;
  for (let l = lo; l <= hi; l++) {
    if ((l - prefix) % BASE64_QUANTUM !== 0) continue;
    const d = Math.abs(l - targetLen);
    if (d < bestDist) { bestDist = d; cut = l; }
  }
  if (cut < 0) {
    // No aligned point fits both limits. Keep the halves attribute-legal; the
    // token will be rejected downstream rather than silently truncated.
    cut = Math.min(targetLen, token.length - RADIUS_ATTR_LIMIT);
    if (cut < 0) cut = Math.floor(token.length / 2);
  }
  return { password: token.slice(0, cut), identity: token.slice(cut) };
}

function parseArgs(argv) {
  const args = {
    amount: 8,
    writeEapolConfig: null,
    eapIdentity: 'ci-cashu-user',
    token: null,
    noDleq: false,
    tokenInUsername: false,
  };
  const positional = [];
  for (let i = 2; i < argv.length; i++) {
    switch (argv[i]) {
      case '--write-eapol-config': args.writeEapolConfig = argv[++i]; break;
      case '--eap-identity': args.eapIdentity = argv[++i]; break;
      case '--token': args.token = argv[++i]; break;
      case '--no-dleq': args.noDleq = true; break;
      case '--token-in-username': args.tokenInUsername = true; break;
      default: positional.push(argv[i]); break;
    }
  }
  if (positional.length > 0) args.amount = parseInt(positional[0], 10);
  return args;
}

function writeEapolConfig(filePath, token, opts) {
  const tokenLen = token.length;
  const fitsSingleField = tokenLen <= RADIUS_ATTR_LIMIT;

  let config;
  let desc;

  if (fitsSingleField && !opts.tokenInUsername) {
    // Single-field: token entirely in password, identity is a placeholder
    config = [
      'network={',
      '    ssid="cashu-ci"',
      '    key_mgmt=IEEE8021X',
      '    eap=TTLS',
      `    identity="${opts.eapIdentity}"`,
      `    password="${token}"`,
      '    phase2="auth=PAP"',
      '    anonymous_identity="anonymous"',
      '}',
    ].join('\n') + '\n';
    desc = `password-only (${tokenLen}b, fits single field)`;
  } else if (fitsSingleField && opts.tokenInUsername) {
    // Single-field: token entirely in identity/username, password is placeholder
    config = [
      'network={',
      '    ssid="cashu-ci"',
      '    key_mgmt=IEEE8021X',
      '    eap=TTLS',
      `    identity="${token}"`,
      `    password="ci-password"`,
      '    phase2="auth=PAP"',
      '    anonymous_identity="anonymous"',
      '}',
    ].join('\n') + '\n';
    desc = `identity-only (${tokenLen}b, fits single field)`;
  } else {
    // Split token: aligned head in password, remainder in identity.
    const { password: passwordPart, identity: identityPart } = splitToken(token);
    config = [
      'network={',
      '    ssid="cashu-ci"',
      '    key_mgmt=IEEE8021X',
      '    eap=TTLS',
      `    identity="${identityPart}"`,
      `    password="${passwordPart}"`,
      '    phase2="auth=PAP"',
      '    anonymous_identity="anonymous"',
      '}',
    ].join('\n') + '\n';
    desc = `split (password=${passwordPart.length}b, identity=${identityPart.length}b)`;
  }

  const dir = path.dirname(filePath);
  if (dir !== '.' && dir !== '/') {
    fs.mkdirSync(dir, { recursive: true });
  }
  fs.writeFileSync(filePath, config, 'utf8');
  process.stderr.write(`Wrote eapol_test config to ${filePath} (${desc})\n`);
}

async function mintToken(amount, noDleq) {
  const { Wallet, getEncodedToken, MintQuoteState } = await import('@cashu/cashu-ts');

  const wallet = new Wallet(MINT_URL);
  await wallet.loadMint();

  const quote = await wallet.createMintQuoteBolt11(amount);
  process.stderr.write(`Quote: ${quote.quote}\n`);

  // Poll until paid (testnut auto-pays dummy invoices)
  let checked = await wallet.checkMintQuoteBolt11(quote.quote);
  let tries = 0;
  while (checked.state !== MintQuoteState.PAID && tries < 30) {
    await new Promise(r => setTimeout(r, 1000));
    checked = await wallet.checkMintQuoteBolt11(quote.quote);
    tries++;
    process.stderr.write(`Poll ${tries}: state=${checked.state}\n`);
  }

  if (checked.state !== MintQuoteState.PAID) {
    process.stderr.write(`ERROR: Quote not paid after ${tries}s\n`);
    process.exit(1);
  }

  const proofs = await wallet.mintProofsBolt11(amount, quote.quote);

  if (noDleq) {
    return getEncodedToken({ mint: MINT_URL, proofs }, { removeDleq: true });
  }

  return getEncodedToken({ mint: MINT_URL, proofs });
}

async function main() {
  const args = parseArgs(process.argv);

  let token;
  if (args.token) {
    token = args.token;
    process.stderr.write(`Using provided token (${token.length} bytes)\n`);
  } else {
    token = await mintToken(args.amount, args.noDleq);
    process.stderr.write(`Minted ${args.amount} sats, token length: ${token.length}${args.noDleq ? ' (no-DLEQ)' : ' (with DLEQ)'}\n`);
  }

  if (args.writeEapolConfig) {
    writeEapolConfig(args.writeEapolConfig, token, args);
  }

  process.stdout.write(token + '\n');
}

// Only run when executed directly, so the split logic can be unit-tested.
if (require.main === module) {
  main().catch(e => { process.stderr.write(`ERROR: ${e.message}\n`); process.exit(1); });
}

module.exports = { splitToken };
