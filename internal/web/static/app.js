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
			for (const error of dialog.querySelectorAll(".dialog-error")) error.textContent = "";
			for (const input of dialog.querySelectorAll("[data-initial]")) input.value = opener.dataset.value ?? "";
			// A dialog for the rows of a table: which row, and its name.
			for (const input of dialog.querySelectorAll("[data-item]")) input.value = opener.dataset.item ?? "";
			for (const text of dialog.querySelectorAll("[data-label]")) text.textContent = opener.dataset.label ?? "";
			dialog.dataset.opener = opener.id;
			dialog.showModal();
			dialog.querySelector("[data-initial]")?.select?.(); // a <select> has no text to mark
		}
		return;
	}
	if (target.closest("[data-close]")) {
		target.closest("dialog")?.close();
		return;
	}
	if (target instanceof HTMLDialogElement && target.open) target.close(); // the backdrop
});

// Sections that can be closed: the open ones are listed in data-open of the
// root element, where app.css finds them, and in localStorage for the next page.
const showSections = () => {
	const open = (document.documentElement.dataset.open ?? "").split(" ");
	for (const toggle of document.querySelectorAll("[data-toggle]")) {
		toggle.setAttribute("aria-expanded", String(open.includes(toggle.dataset.toggle)));
	}
};
const setSection = (key, opened) => {
	const root = document.documentElement;
	const open = new Set((root.dataset.open ?? "").split(" ").filter(Boolean));
	if (opened) open.add(key);
	else open.delete(key);
	root.dataset.open = [...open].join(" ");
	try {
		localStorage.setItem("tasmota-zigbee-open", root.dataset.open);
	} catch {
		// storage unavailable: the choice lasts for this page only
	}
	showSections();
};
showSections();
document.addEventListener("click", (event) => {
	const toggle = event.target instanceof Element && event.target.closest("[data-toggle]");
	if (toggle) setSection(toggle.dataset.toggle, toggle.getAttribute("aria-expanded") !== "true");
});

// The tree of bridges and devices (bridgeTree in layout.templ) is on the page
// twice: next to it and in the drawer. All branches are open at first; the
// closed ones are kept in localStorage.
const showTree = (() => {
	const key = "tasmota-zigbee-closed-branches";
	let closed = new Set();
	try {
		closed = new Set(JSON.parse(localStorage.getItem(key) ?? "[]"));
	} catch {
		// storage unavailable or damaged: everything is open
	}
	const show = (root) => {
		for (const branch of root.querySelectorAll("[data-branch]")) {
			const open = !closed.has(branch.dataset.branch);
			branch.querySelector("[data-branch-toggle]").setAttribute("aria-expanded", String(open));
			branch.querySelector("ul").hidden = !open;
		}
	};
	show(document);
	document.addEventListener("click", (event) => {
		const toggle = event.target instanceof Element && event.target.closest("[data-branch-toggle]");
		if (!toggle) return;
		const { branch } = toggle.closest("[data-branch]").dataset;
		if (!closed.delete(branch)) closed.add(branch);
		try {
			localStorage.setItem(key, JSON.stringify([...closed]));
		} catch {
			// the choice lasts for this page only
		}
		show(document);
	});
	// The device or the bridge of the page can be far down.
	const side = document.querySelector("[data-tree-side]");
	const current = side?.querySelector("[aria-current=page]") ?? side?.querySelector("[aria-current]");
	if (current) {
		const below = current.getBoundingClientRect().bottom - side.getBoundingClientRect().bottom;
		if (below > 0) side.scrollTop += below + side.clientHeight / 2;
	}

	return (element) => {
		if (!element) return;
		show(element);
		for (const tree of document.querySelectorAll("[data-bridge-tree]")) {
			if (tree.isEqualNode(element)) continue;
			// The focus stays on the same entry.
			const controls = (root) => [...root.querySelectorAll("a, button")];
			const same = (control) => control.getAttribute("href") ?? control.closest("[data-branch]").dataset.branch;
			const focused = tree.contains(document.activeElement) ? same(document.activeElement) : null;
			const next = element.cloneNode(true);
			tree.replaceWith(next);
			if (focused !== null) controls(next).find((control) => same(control) === focused)?.focus({ preventScroll: true });
		}
		for (const name of document.querySelectorAll("[data-bridge-current]")) name.textContent = element.dataset.current;
	};
})();

// Text fields with a list to choose from (knxField in knx.templ). The server
// searches. The list opens with a click, by typing or with the arrow down, and
// shows everything until something is typed. Focus stays in the field.
(() => {
	const delay = 150;
	const gap = 4; // between field and list
	let open = null; // the open field: { box, input, list }
	let timer = 0;
	let request = null;

	const parts = (target) => {
		const box = target instanceof Element ? target.closest("[data-lookup]") : null;
		return box && { box, input: box.querySelector("input"), list: box.querySelector(".lookup-list") };
	};
	const options = () => [...(open?.list.querySelectorAll("[role=option]") ?? [])];
	const active = () => open?.list.querySelector("[aria-selected=true]");

	// Below the field, or above it if there is more room, within the part of
	// the page that a keyboard on the screen leaves visible.
	const place = () => {
		if (!open) return;
		const field = open.input.getBoundingClientRect();
		const view = window.visualViewport;
		const top = view?.offsetTop ?? 0;
		const bottom = top + (view?.height ?? window.innerHeight);
		const below = bottom - field.bottom - 2 * gap;
		const above = field.top - top - 2 * gap;
		const up = below < 220 && above > below;
		const { style } = open.list;
		style.left = `${field.left}px`;
		style.width = `${field.width}px`;
		style.maxHeight = `${Math.max(80, Math.min(320, up ? above : below))}px`;
		style.top = up ? "auto" : `${field.bottom + gap}px`;
		style.bottom = up ? `${document.documentElement.clientHeight - field.top + gap}px` : "auto";
	};

	const close = () => {
		clearTimeout(timer);
		request?.abort();
		if (!open) return;
		open.list.hidden = true;
		open.list.replaceChildren();
		open.list.removeAttribute("style"); // htmx would copy it, which the CSP forbids
		open.input.setAttribute("aria-expanded", "false");
		open.input.removeAttribute("aria-activedescendant");
		open = null;
	};

	const note = (text) => {
		const line = document.createElement("p");
		line.className = "lookup-note";
		line.textContent = text;
		open.list.replaceChildren(line);
	};

	const load = async (search) => {
		request?.abort();
		const current = (request = new AbortController());
		const field = open;
		let html = "";
		try {
			const response = await fetch(`${field.box.dataset.lookup}&q=${encodeURIComponent(search)}`, { signal: current.signal });
			if (response.ok) html = await response.text();
		} catch {
			// no answer, or not needed any more
		}
		if (current.signal.aborted || open !== field) return;
		if (html) field.list.innerHTML = html;
		else note("The list is not available. You can still type an address.");
		field.list.scrollTop = 0;
		field.input.removeAttribute("aria-activedescendant");
		options().forEach((option, i) => {
			option.id = `${field.list.id}-${i}`;
			if (option.dataset.address === field.input.value.trim()) {
				option.classList.add("current");
				option.scrollIntoView({ block: "nearest" });
			}
		});
		place();
	};

	const show = (field, search, wait) => {
		if (open?.input !== field.input) {
			close();
			open = field;
			field.list.hidden = false;
			field.input.setAttribute("aria-expanded", "true");
			note("Loading…");
			place();
		}
		clearTimeout(timer);
		timer = setTimeout(load, wait, search);
	};

	const mark = (option) => {
		active()?.setAttribute("aria-selected", "false");
		option.setAttribute("aria-selected", "true");
		option.scrollIntoView({ block: "nearest" });
		open.input.setAttribute("aria-activedescendant", option.id);
	};

	const choose = (option) => {
		open.input.value = option.dataset.address;
		open.box.querySelector(".lookup-title").textContent = option.dataset.title;
		close();
	};

	document.addEventListener("click", (event) => {
		const field = parts(event.target);
		if (open && field?.box !== open.box) close();
		if (!field) return;
		const option = event.target.closest("[role=option]");
		if (option) {
			choose(option);
		} else if (event.target === field.input && open?.input !== field.input) {
			field.input.select(); // typing replaces the address
			show(field, "", 0);
		}
	});
	// A press on the list must not take the focus away from the field.
	document.addEventListener("mousedown", (event) => {
		if (event.target instanceof Element && event.target.closest(".lookup-list")) event.preventDefault();
	});
	document.addEventListener("input", (event) => {
		const field = parts(event.target);
		if (!field) return;
		field.box.querySelector(".lookup-title").textContent = "";
		show(field, field.input.value, delay);
	});
	document.addEventListener("focusout", (event) => {
		if (open && event.target === open.input) close();
	});
	document.addEventListener("keydown", (event) => {
		const field = parts(event.target);
		if (!field || event.isComposing) return;
		const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
		if (step) {
			event.preventDefault();
			if (!open) {
				show(field, "", 0);
				return;
			}
			const all = options();
			if (!all.length) return;
			const at = all.indexOf(active());
			mark(all[at < 0 ? (step > 0 ? 0 : all.length - 1) : (at + step + all.length) % all.length]);
		} else if (event.key === "Enter" && active()) {
			event.preventDefault();
			choose(active());
		} else if (event.key === "Escape" && open) {
			event.preventDefault(); // the dialog stays open
			close();
		}
	});
	document.addEventListener("submit", close, true);
	document.addEventListener("close", close, true); // the dialog
	document.addEventListener("scroll", (event) => {
		if (open && event.target !== open.list) place();
	}, true);
	window.addEventListener("resize", place);
	window.visualViewport?.addEventListener("resize", place);
	window.visualViewport?.addEventListener("scroll", place);
})();

// Live data: one EventSource per page. The server sends finished HTML:
//   snapshot        the live region of the page (id "live"), first after every
//                   connection and then whenever it has changed
//   device          one row of the device list (id "device-…"), new or changed
//   device-removed  the id of a row
//   bridge          the segments of the status bar
//   bridge-line     name and address of the bridge in the heading; only on
//                   pages whose heading is outside the live region
// Regions and rows carry a revision: an older one never replaces a newer one.
// Controls have ids, so the focus finds them again after an update.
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

	const revision = (element) => Number(element?.dataset.revision) || 0;
	const region = () => document.getElementById("live");

	// Replaces an element and keeps the keyboard focus on the same control.
	const replace = (target, element) => {
		const active = document.activeElement;
		const id = target.contains(active) ? active.id : "";
		target.replaceWith(element);
		window.htmx.process(element);
		if (id) document.getElementById(id)?.focus({ preventScroll: true });
		applied();
	};

	// A running command locks its control, which takes the focus away. It goes
	// back to the control with the result, unless it moved on meanwhile.
	let used = "";
	const restoreFocus = () => {
		if (!used || document.querySelector("dialog[open]")) return;
		const active = document.activeElement;
		// An element of a dialog that was just closed keeps the focus for a moment.
		if (active && active !== document.body && !active.closest("dialog")) {
			if (!active.disabled) used = "";
			return;
		}
		const control = document.getElementById(used);
		if (!control || control.disabled) return;
		control.focus({ preventScroll: true });
		used = "";
	};

	// The network map is replaced as a whole, but stays where it was moved to.
	let mapScroll = 0;
	document.addEventListener("scroll", (event) => {
		if (event.target.id === "map-scroll") mapScroll = event.target.scrollLeft;
	}, true);

	// After every update of the page, by the stream or by an answer.
	const applied = () => {
		const map = document.getElementById("map-scroll");
		if (map && map.scrollLeft !== mapScroll) map.scrollLeft = mapScroll;
		const title = region()?.dataset.title;
		if (title) {
			document.title = `${title} · Tasmota Zigbee`;
			const heading = document.querySelector(".ph-title");
			if (heading) heading.textContent = title;
		}
		showSections();
		countDown();
		restoreFocus();
	};

	// Countdown: the server says how many seconds are left, the clock of the
	// browser may be wrong.
	const deadlines = new WeakMap();
	const countDown = () => {
		for (const element of document.querySelectorAll("[data-countdown]")) {
			if (!deadlines.has(element)) deadlines.set(element, performance.now() + 1000 * Number(element.dataset.countdown));
			element.textContent = `${Math.max(0, Math.ceil((deadlines.get(element) - performance.now()) / 1000))} s`;
		}
	};
	setInterval(countDown, 500);

	const parse = (html) => {
		const template = document.createElement("template");
		template.innerHTML = html.trim();
		return template.content.firstElementChild;
	};

	// While a slider is moved, or an answer is on its way, the region stays as
	// it is; the last update is applied afterwards.
	const settle = 700; // longer than the delay of the sliders (hx-trigger)
	let dragging = false;
	let busyUntil = 0;
	let requests = 0;
	let waiting = null;
	const held = () => dragging || requests > 0 || performance.now() < busyUntil;
	const showRegion = (element) => {
		if (held()) {
			waiting = element;
			return;
		}
		waiting = null;
		const old = region();
		if (old && element && revision(element) >= revision(old)) replace(old, element);
	};
	const release = () => {
		if (waiting && !held()) showRegion(waiting);
	};
	const hold = () => {
		busyUntil = performance.now() + settle;
		setTimeout(release, settle + 20);
	};
	const isSlider = (target) => target instanceof HTMLInputElement && target.type === "range";

	document.addEventListener("pointerdown", (event) => {
		if (isSlider(event.target) && !event.target.disabled) dragging = true;
	});
	for (const name of ["pointerup", "pointercancel"]) {
		document.addEventListener(name, () => {
			if (!dragging) return;
			dragging = false;
			hold();
		});
	}

	// The words of SliderView.Text (views.go).
	const sliderText = (slider) => {
		const value = Number(slider.value);
		return slider.id === "color-temperature" ? `${Math.round(1e5 / value) * 10} K (${value} mired)` : `${value} %`;
	};
	document.addEventListener("input", (event) => {
		const slider = event.target;
		if (!isSlider(slider)) return;
		hold();
		const text = sliderText(slider);
		slider.setAttribute("aria-valuetext", text);
		const output = slider.closest(".control")?.querySelector("output");
		if (output) output.textContent = text;
	});

	document.addEventListener("htmx:configRequest", (event) => {
		event.detail.parameters.csrf_token = region()?.dataset.csrf ?? "";
	});
	// After a new sign-in in another tab, only the region has the new token.
	document.addEventListener("submit", (event) => {
		const token = region()?.dataset.csrf;
		if (token && event.target.matches("[data-sign-out]")) event.target.elements.csrf_token.value = token;
	});
	document.addEventListener("htmx:beforeRequest", (event) => {
		requests++;
		const control = event.detail.requestConfig?.triggeringEvent?.submitter ?? event.detail.elt;
		if (control?.id && !control.closest("dialog")) used = control.id;
	});
	// On the document, because the element that sent the request may be gone:
	// htmx then triggers the event there.
	document.addEventListener("htmx:afterRequest", (event) => {
		requests = Math.max(0, requests - 1);
		busyUntil = 0;
		const dialog = event.detail.elt?.closest?.("dialog");
		if (dialog && event.detail.successful) {
			used = dialog.dataset.opener ?? "";
			dialog.close();
			// The result of a command appears in its section.
			const section = document.getElementById(used)?.closest("[data-section]");
			if (section) setSection(section.dataset.section, true);
		}
		// So does the result of a button without a dialog.
		if (!dialog && event.detail.successful && event.detail.requestConfig?.verb === "post") {
			const section = event.detail.requestConfig.elt?.closest?.("[data-section]");
			if (section) setSection(section.dataset.section, true);
		}
		release();
		applied();
	});

	const showDevice = (row) => {
		if (!row) return;
		const old = document.getElementById(row.id);
		if (old) {
			if (revision(row) >= revision(old)) replace(old, row);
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

	// The browser does not say why it was refused the stream. Without a session,
	// the page is loaded again and shows the sign-in.
	const checkSession = async () => {
		try {
			const { status } = await fetch(document.body.dataset.session, { cache: "no-store" });
			if (status === 401 || status === 403) window.location.reload();
		} catch {
			// no connection: open() tries again
		}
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
				checkSession();
			}
		});
		source.addEventListener("snapshot", (event) => {
			showRegion(parse(event.data));
			showConnection(true);
		});
		source.addEventListener("device", (event) => showDevice(parse(event.data)));
		source.addEventListener("device-removed", (event) => document.getElementById(event.data)?.remove());
		source.addEventListener("bridge", (event) => {
			const segments = document.getElementById("status-segments");
			const element = parse(event.data);
			if (segments && element) segments.replaceWith(element);
		});
		source.addEventListener("bridges", (event) => showTree(parse(event.data)));
		source.addEventListener("bridge-line", (event) => {
			const line = document.getElementById("bridge-line");
			const element = parse(event.data);
			// Unchanged, it stays: the link keeps the focus.
			if (line && element && !line.isEqualNode(element)) line.replaceWith(element);
		});
	};

	// pageshow also fires when the page comes back from the back/forward cache.
	window.addEventListener("pageshow", open);
	window.addEventListener("pagehide", close);

	// The answer to a click says "running", but the result may already have
	// arrived on the stream.
	document.addEventListener("htmx:beforeSwap", (event) => {
		const { target, serverResponse } = event.detail;
		if (!target?.dataset?.revision) return; // the error line of a dialog
		const current = document.getElementById(target.id);
		if (!current || revision(parse(serverResponse)) < revision(current)) event.detail.shouldSwap = false;
	});

	// No answer at all: the server or the network is gone.
	document.addEventListener("htmx:sendError", () => showConnection(false));
})();
