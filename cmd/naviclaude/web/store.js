// What the page knows about the sessions, shared by the list and the chat.
export const store = { groups: [], counts: {}, loaded: false, filter: "", copies: new Set(), starting: new Map() };

export const rows = () => store.groups.flatMap((g) => g.rows);
export const rowOf = (pane) => rows().find((r) => r.pane_id === pane);
// attention lists who needs the user, in the order of the terminal's Space key: waiting, then done.
export const attention = (except) => {
  const all = rows().filter((r) => r.pane_id !== except);
  return [...all.filter((r) => r.status === "waiting"), ...all.filter((r) => r.status === "done")];
};
// isStarting is true for a pane opened from here until Claude shows up in it, for a minute at most.
export const isStarting = (pane) => Date.now() - (store.starting.get(pane) ?? 0) < 60000;
export const linkTo = (pane, agent) => "#s/" + encodeURIComponent(pane) + (agent ? "/" + encodeURIComponent(agent) : "");
export const refresh = () => dispatchEvent(new Event("refresh"));
