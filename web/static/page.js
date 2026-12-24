// Search as soon as a filter changes, leaving empty ones out of the address.
// Without JavaScript the form still works, with an Apply button.
const form = document.getElementById("filters");
form.addEventListener("change", () => form.requestSubmit());
form.addEventListener("submit", () => {
  sessionStorage.setItem("filterScroll", form.scrollTop);
  for (const el of form.elements) if (el.name && !el.value) el.disabled = true;
});
form.scrollTop = sessionStorage.getItem("filterScroll") || 0;
// Coming back with the back button can show the old page with its empty fields still off.
addEventListener("pageshow", (e) => {
  if (e.persisted) for (const el of form.elements) el.disabled = false;
});
