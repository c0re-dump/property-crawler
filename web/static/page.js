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

// The star saves in the background, so the page doesn't jump. An ad you unstar
// stays in view until the next search, in case it was a slip.
document.addEventListener("submit", async (e) => {
  if (!e.target.matches(".fav form")) return;
  e.preventDefault();
  const button = e.target.querySelector("button");
  const on = button.value;
  button.disabled = true;
  try {
    const r = await fetch(e.target.action, { method: "POST", body: new URLSearchParams({ on }), redirect: "manual" });
    if (r.type !== "opaqueredirect") throw new Error(r.status);
    button.setAttribute("aria-pressed", on);
    button.value = on === "true" ? "false" : "true";
  } catch {
    alert("Couldn't save the favourite. Is the crawler running?");
  }
  button.disabled = false;
});
