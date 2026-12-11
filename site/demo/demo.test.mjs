import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

const html = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
const data = JSON.parse(html.match(/<script type="application\/json" id="council-demo">([\s\S]*?)<\/script>/)[1]);

const statement = (seat, round) =>
  data.rounds.find((r) => r.number === round)?.statements.find((s) => s.seat === seat)?.text;

// The demo exists to show that a quote can be checked. If its own quotes do not
// appear in its own transcript, it teaches the opposite of what it claims.
test('every claim quote appears in the referenced seat and round', () => {
  for (const claim of data.claims) {
    const text = statement(claim.evidence.seat, claim.evidence.round);
    assert.ok(text, `${claim.id}: missing ${claim.evidence.seat} round ${claim.evidence.round}`);
    assert.ok(text.includes(claim.evidence.quote), `${claim.id}: quote is not in the statement`);
  }
});

test('the tamper example actually removes the quote it is meant to break', () => {
  const target = statement(data.tamper.seat, data.tamper.round);
  const broken = data.claims.find((c) => c.evidence.seat === data.tamper.seat && c.evidence.round === data.tamper.round);
  assert.ok(broken, 'tamper target should back a claim');
  assert.ok(target.includes(broken.evidence.quote), 'pristine transcript should contain the quote');
  assert.ok(!data.tamper.text.includes(broken.evidence.quote), 'tampered transcript must not contain it');
});

test('the page is self-contained', () => {
  const external = html.match(/(?:src|href)="https?:\/\/[^"]+"/gi) || [];
  // Only navigation links are allowed; no scripts, styles, images, or fonts.
  assert.deepEqual(external.filter((ref) => !ref.startsWith('href=')), []);
  assert.doesNotMatch(html, /@import|url\(\s*['"]?https?:/i);
});

test('the sample is labelled as synthetic', () => {
  assert.match(html, /Synthetic session/);
  assert.match(html, /no model was called for this page/i);
});
