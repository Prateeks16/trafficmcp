// A text area turns every line break into "\n". A captured body often has
// "\r\n", which should go out again as it was. So as long as nobody has typed in
// the area, we go by the text that we put in. And if that had only "\r\n", as in
// a multipart form, every line break of the edited text becomes one again.
const givenTexts = new WeakMap();

export function setText(input, text) {
  input.value = text;
  givenTexts.set(input, { given: text, shown: input.value });
}

export function textOf(input) {
  const known = givenTexts.get(input);
  if (known?.shown === input.value) return known.given;
  return known && hasOnlyCRLF(known.given) ? input.value.replace(/\r?\n/g, '\r\n') : input.value;
}

function hasOnlyCRLF(text) {
  return text.includes('\r\n') && !/[\r\n]/.test(text.replaceAll('\r\n', ''));
}
