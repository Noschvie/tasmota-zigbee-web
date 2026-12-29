// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later
// tasmota-zigbee-web - browser scripts
//
// Theme, menus and phone header are taken from the Phylax Syslog Viewer
// (github.com/Noschvie/phylax-syslog-service, viewer/internal/web/static/app.js,
// commit cf5f0f3).

// Theme (A-1, A-5): the segmented control Light / Dark / Auto in the user
// menu. Light and Dark are stored in localStorage; Auto removes the key and
// follows the system (prefers-color-scheme), also when it changes while the
// page is open. The menu is rendered with Auto pressed; apply() marks the
// stored choice.
(() => {
	const root = document.documentElement;
	const key = "tasmota-zigbee-theme";
	const system = window.matchMedia("(prefers-color-scheme: dark)");
	const stored = () => {
		try {
			const value = localStorage.getItem(key);
			return value === "light" || value === "dark" ? value : "auto";
		} catch {
			return "auto";
		}
	};
	const apply = () => {
		const choice = stored();
		root.dataset.theme = choice === "auto" ? (system.matches ? "dark" : "light") : choice;
		for (const button of document.querySelectorAll("[data-theme-choice]")) {
			button.setAttribute("aria-pressed", String(button.dataset.themeChoice === choice));
		}
		for (const note of document.querySelectorAll("[data-theme-note]")) note.hidden = choice !== "auto";
	};

	apply();
	document.addEventListener("DOMContentLoaded", apply);
	system.addEventListener("change", apply);
	document.addEventListener("click", (event) => {
		const target = event.target;
		if (!(target instanceof Element)) return;
		const button = target.closest("[data-theme-choice]");
		if (!button) return;
		try {
			if (button.dataset.themeChoice === "auto") localStorage.removeItem(key);
			else localStorage.setItem(key, button.dataset.themeChoice);
		} catch {
			// storage unavailable: the choice lasts for this page only
			root.dataset.theme = button.dataset.themeChoice === "auto" ? (system.matches ? "dark" : "light") : button.dataset.themeChoice;
			return;
		}
		apply();
	});
})();

// Menus (S-4): <details data-menu> opens without JavaScript; this closes it
// on Escape (focus back on its button) and on a click outside it.
(() => {
	const openMenus = () => document.querySelectorAll("details[data-menu][open]");
	document.addEventListener("keydown", (event) => {
		if (event.key !== "Escape") return;
		for (const menu of openMenus()) {
			menu.open = false;
			menu.querySelector("summary")?.focus();
		}
	});
	document.addEventListener("click", (event) => {
		const target = event.target;
		for (const menu of openMenus()) {
			if (!(target instanceof Node) || !menu.contains(target)) menu.open = false;
		}
	});
})();

// Phone header (S-6a): buttons with data-dialog open the navigation drawer or
// the account sheet as a modal <dialog>; [data-close] and a click on the
// backdrop close it, Escape closes it natively. An open user menu closes.
document.addEventListener("click", (event) => {
	const target = event.target;
	if (!(target instanceof Element)) return;
	const opener = target.closest("[data-dialog]");
	if (opener) {
		const dialog = document.getElementById(opener.dataset.dialog);
		if (dialog instanceof HTMLDialogElement && typeof dialog.showModal === "function") {
			event.preventDefault();
			for (const menu of document.querySelectorAll("details[data-menu][open]")) menu.open = false;
			dialog.showModal();
		}
		return;
	}
	if (target.closest("[data-close]")) {
		target.closest("dialog")?.close();
		return;
	}
	if (target instanceof HTMLDialogElement && target.open) target.close(); // the backdrop
});

// Live data: one EventSource per page. The server sends finished HTML:
//   snapshot        the whole live region, first after every connection
//   device          one table row (id "device-…"), new or changed
//   device-removed  the id of a row
//   bridge          the segments of the status bar
// The browser reconnects by itself after a connection loss, but gives up when
// a proxy answers with an error (e.g. 502 while the server restarts); then
// the stream is opened again here.
(() => {
	const retryDelay = 3000;
	let source = null;
	let timer = 0;

	const showConnection = (connected) => {
		const notice = document.querySelector("[data-live-lost]");
		if (notice) notice.hidden = connected;
	};

	const revision = (row) => Number(row?.dataset.revision) || 0;

	// Replaces an element and keeps the keyboard focus on the same button.
	const replace = (target, element) => {
		const active = document.activeElement;
		const row = target.contains(active) ? active.closest("[data-device]") : null;
		const value = row ? active.value : "";
		target.replaceWith(element);
		window.htmx.process(element);
		if (row) {
			const next = document.getElementById(row.id);
			next?.querySelector(`button[value="${CSS.escape(value)}"]:enabled`)?.focus();
		}
	};

	// A running command locks its buttons, which takes the focus away. It goes
	// back to the pressed button with the result, unless it moved on meanwhile.
	let pressed = null;
	document.addEventListener("htmx:beforeRequest", (event) => {
		const button = event.detail.requestConfig?.triggeringEvent?.submitter;
		const row = button?.closest("[data-device]");
		if (row) pressed = { id: row.id, value: button.value };
	});
	const restoreFocus = () => {
		if (!pressed) return;
		if (document.activeElement && document.activeElement !== document.body) {
			if (!document.activeElement.disabled) pressed = null;
			return;
		}
		const button = document.getElementById(pressed.id)?.querySelector(`button[value="${CSS.escape(pressed.value)}"]:enabled`);
		if (!button) return;
		button.focus({ preventScroll: true });
		pressed = null;
	};

	const parse = (html) => {
		const template = document.createElement("template");
		template.innerHTML = html.trim();
		return template.content.firstElementChild;
	};

	const showDevice = (row) => {
		if (!row) return;
		const old = document.getElementById(row.id);
		if (old) {
			if (revision(row) >= revision(old)) replace(old, row);
			restoreFocus();
			return;
		}
		const rows = document.querySelector("[data-device-rows]");
		if (!rows) return;
		const next = [...rows.children].find((other) => other.dataset.sort > row.dataset.sort);
		rows.insertBefore(row, next ?? null);
		window.htmx.process(row);
	};

	const close = () => {
		clearTimeout(timer);
		source?.close();
		source = null;
	};

	const open = () => {
		const url = document.querySelector("[data-events]")?.dataset.events;
		if (!url) return;
		close();
		source = new EventSource(url);
		source.addEventListener("error", () => {
			showConnection(false);
			if (source?.readyState === EventSource.CLOSED) {
				clearTimeout(timer);
				timer = setTimeout(open, retryDelay);
			}
		});
		source.addEventListener("snapshot", (event) => {
			const region = document.getElementById("live");
			const element = parse(event.data);
			if (region && element) replace(region, element);
			restoreFocus();
			showConnection(true);
		});
		source.addEventListener("device", (event) => showDevice(parse(event.data)));
		source.addEventListener("device-removed", (event) => document.getElementById(event.data)?.remove());
		source.addEventListener("bridge", (event) => {
			const segments = document.getElementById("status-segments");
			const element = parse(event.data);
			if (segments && element) segments.replaceWith(element);
		});
	};

	// pageshow also fires when the page comes back from the back/forward cache.
	window.addEventListener("pageshow", open);
	window.addEventListener("pagehide", close);

	// The answer to a click says "running", but the result may already have
	// arrived on the stream: an older row never replaces a newer one.
	document.addEventListener("htmx:beforeSwap", (event) => {
		const { target, serverResponse } = event.detail;
		if (!target?.matches?.("[data-device]")) return;
		const current = document.getElementById(target.id);
		if (!current || revision(parse(serverResponse)) < revision(current)) event.detail.shouldSwap = false;
	});

	// No answer at all: the server or the network is gone.
	document.addEventListener("htmx:sendError", () => showConnection(false));
})();
