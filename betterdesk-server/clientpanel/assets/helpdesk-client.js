(() => {
    "use strict";

    const page = document.body.dataset.page;
    const csrfMeta = document.querySelector('meta[name="csrf-token"]');
    const csrf = csrfMeta ? csrfMeta.getAttribute("content") || "" : "";
    const currentUsername = document.body.dataset.username || "";

    function storageGet(key) {
        try { return window.localStorage.getItem(key) || ""; } catch (_) { return ""; }
    }
    function storageSet(key, value) {
        try { window.localStorage.setItem(key, value); } catch (_) { /* ignore */ }
    }
    function seenKey(ticketId) { return `hc_seen:${currentUsername}:${ticketId}`; }
    function markTicketSeen(ticket) {
        if (!ticket || !ticket.id) return;
        storageSet(seenKey(ticket.id), ticket.updated_at || new Date().toISOString());
    }
    function ticketHasUnread(ticket) {
        const seen = storageGet(seenKey(ticket.id));
        return !!seen && !!ticket.updated_at && String(ticket.updated_at) > seen;
    }

    const liveUnread = new Set();

    // Live ticket chat stream. Reconnects with backoff and reports its state so
    // pages can poll while the socket is unavailable.
    function connectHelpdeskEvents(handlers) {
        const opts = handlers || {};
        let socket = null;
        let closed = false;
        let connected = false;
        let retryDelay = 1000;

        function report(status) {
            if (typeof opts.onStatus === "function") opts.onStatus(status, connected);
        }
        function schedule() {
            if (closed) return;
            setTimeout(connect, retryDelay);
            retryDelay = Math.min(retryDelay * 2, 15000);
        }
        function connect() {
            if (closed) return;
            if (typeof WebSocket !== "function") {
                report("polling");
                schedule();
                return;
            }
            const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
            try {
                socket = new WebSocket(`${proto}//${window.location.host}/api/helpdesk/events`);
            } catch (_) {
                report("polling");
                schedule();
                return;
            }
            socket.onopen = () => {
                retryDelay = 1000;
                connected = true;
                report("live");
                if (typeof opts.onOpen === "function") opts.onOpen(true);
            };
            socket.onmessage = (event) => {
                let data;
                try { data = JSON.parse(event.data); } catch (_) { return; }
                if (data && data.type === "ticket_chat" && typeof opts.onMessage === "function") {
                    opts.onMessage(data);
                }
            };
            socket.onclose = () => {
                const wasConnected = connected;
                connected = false;
                if (wasConnected) report("polling");
                if (!closed) schedule();
            };
            socket.onerror = () => {
                try { if (socket) socket.close(); } catch (_) { /* already closing */ }
            };
        }
        connect();
        return {
            isConnected: () => connected,
            close: () => {
                closed = true;
                connected = false;
                try { if (socket) socket.close(); } catch (_) { /* already closed */ }
            }
        };
    }

    /* ---------- theme ---------- */

    const THEME_KEY = "hc_theme";

    function applyStoredTheme() {
        let stored = "";
        try { stored = window.localStorage.getItem(THEME_KEY) || ""; } catch (_) { stored = ""; }
        if (stored === "light" || stored === "dark") {
            document.documentElement.dataset.theme = stored;
        }
    }

    function currentTheme() {
        const explicit = document.documentElement.dataset.theme;
        if (explicit === "light" || explicit === "dark") return explicit;
        return window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    }

    function wireThemeToggle() {
        const button = document.getElementById("hc-theme-toggle");
        if (!button) return;
        button.addEventListener("click", () => {
            const next = currentTheme() === "dark" ? "light" : "dark";
            document.documentElement.dataset.theme = next;
            try { window.localStorage.setItem(THEME_KEY, next); } catch (_) { /* ignore */ }
        });
    }

    applyStoredTheme();

    /* ---------- shared helpers ---------- */

    function readJSON(response) {
        return response.json().catch(() => ({}));
    }

    async function apiFetch(method, url, body) {
        const headers = { "Accept": "application/json" };
        if (method !== "GET" && method !== "HEAD") {
            headers["Content-Type"] = "application/json";
            headers["X-CSRF-Token"] = csrf;
        }
        const response = await fetch(url, {
            method,
            credentials: "same-origin",
            headers,
            body: body === undefined ? undefined : JSON.stringify(body)
        });
        if (response.status === 401) {
            window.location.replace("/login");
            throw new Error("Session expired");
        }
        const payload = await readJSON(response);
        if (response.status === 403 && payload.error === "password_change_required") {
            window.location.replace("/account/password");
            throw new Error("Password change required");
        }
        if (!response.ok || payload.success === false) {
            const error = new Error(payload.code === "seat_limit_exceeded" ? "Company account seat limit reached. Contact an administrator." : payload.error || "Request failed");
            error.status = response.status;
            throw error;
        }
        return payload;
    }

    function parseDate(value) {
        if (!value) return null;
        let text = String(value).trim();
        if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(text)) {
            text = text.replace(" ", "T") + "Z";
        } else if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}[+-]\d{2}(:?\d{2})?$/.test(text)) {
            text = text.replace(" ", "T");
        }
        const date = new Date(text);
        return Number.isNaN(date.getTime()) ? null : date;
    }

    function formatDate(value) {
        const date = parseDate(value);
        if (!date) return "—";
        return date.toLocaleString(undefined, {
            year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit"
        });
    }

    function formatShortDate(value) {
        const date = parseDate(value);
        if (!date) return "—";
        return date.toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
    }

    function formatDuration(milliseconds) {
        const totalMinutes = Math.max(0, Math.round(milliseconds / 60000));
        const days = Math.floor(totalMinutes / 1440);
        const hours = Math.floor((totalMinutes % 1440) / 60);
        const minutes = totalMinutes % 60;
        if (days > 0) return `${days}d ${hours}h`;
        if (hours > 0) return `${hours}h ${minutes}m`;
        return `${minutes}m`;
    }

    function slaInfo(ticket, now) {
        if (!ticket || !ticket.sla_due_at) return null;
        if (ticket.status === "resolved" || ticket.status === "closed") return null;
        const due = parseDate(ticket.sla_due_at);
        if (!due) return null;
        const diff = due.getTime() - now.getTime();
        if (diff < 0) {
            return { text: `${formatDuration(-diff)} overdue`, overdue: true };
        }
        return { text: `${formatDuration(diff)} left`, overdue: false };
    }

    function statusLabel(status) {
        switch (status) {
            case "open": return "Open";
            case "in_progress": return "In progress";
            case "resolved": return "Resolved";
            case "closed": return "Closed";
            default: return status || "Unknown";
        }
    }

    function priorityLabel(priority) {
        switch (priority) {
            case "low": return "Low";
            case "medium": return "Medium";
            case "high": return "High";
            case "critical": return "Critical";
            default: return priority || "Medium";
        }
    }

    function categoryLabel(category) {
        switch (category) {
            case "general": return "General";
            case "hardware": return "Hardware";
            case "software": return "Software";
            case "network": return "Network";
            case "access": return "Access";
            case "other": return "Other";
            default: return category || "General";
        }
    }

    function badge(className, text) {
        const span = document.createElement("span");
        span.className = className;
        span.textContent = text;
        return span;
    }

    function buildTicketRow(ticket, now) {
        const row = document.createElement("a");
        row.className = "hc-ticket-row";
        row.href = `/tickets/${encodeURIComponent(ticket.id)}`;
        row.dataset.ticketId = String(ticket.id);
        const unread = liveUnread.has(String(ticket.id)) || ticketHasUnread(ticket);
        if (unread) row.classList.add("is-unread");

        const main = document.createElement("span");
        main.className = "hc-ticket-row-main";

        const title = document.createElement("span");
        title.className = "hc-ticket-row-title";
        title.textContent = ticket.title || "Untitled";
        main.appendChild(title);

        const meta = document.createElement("span");
        meta.className = "hc-ticket-row-meta";
        meta.textContent = `#${ticket.id} · ${categoryLabel(ticket.category)} · updated ${formatShortDate(ticket.updated_at || ticket.created_at)}`;
        main.appendChild(meta);
        row.appendChild(main);

        const side = document.createElement("span");
        side.className = "hc-ticket-row-side";
        if (unread) side.appendChild(badge("hc-unread-pill", "New"));
        side.appendChild(badge(`hc-badge ${ticket.status}`, statusLabel(ticket.status)));
        const sla = slaInfo(ticket, now);
        if (sla) {
            const slaEl = document.createElement("span");
            slaEl.className = "hc-ticket-sla" + (sla.overdue ? " is-overdue" : "");
            slaEl.textContent = sla.text;
            side.appendChild(slaEl);
        }
        row.appendChild(side);
        return row;
    }

    function showAlert(element, message) {
        if (!element) return;
        element.textContent = message || "Something went wrong.";
        element.hidden = false;
    }

    function hideAlert(element) {
        if (!element) return;
        element.hidden = true;
        element.textContent = "";
    }

    function wireShell() {
        const logout = document.getElementById("hc-logout");
        logout?.addEventListener("click", async () => {
            logout.disabled = true;
            try {
                await fetch("/api/helpdesk/session/logout", {
                    method: "POST",
                    credentials: "same-origin",
                    headers: { "Accept": "application/json", "X-CSRF-Token": csrf || "" }
                });
            } finally {
                window.location.replace("/login");
            }
        });

        const sidebar = document.getElementById("hc-sidebar");
        const menuToggle = document.getElementById("hc-menu-toggle");
        menuToggle?.addEventListener("click", () => {
            if (!sidebar) return;
            const open = sidebar.classList.toggle("is-open");
            menuToggle.setAttribute("aria-expanded", open ? "true" : "false");
        });
    }

    wireShell();
    wireThemeToggle();

    /* ---------- login ---------- */

    if (page === "login") {
        const errorBox = document.getElementById("hc-error");
        const form = document.getElementById("hc-login-form");
        const submit = document.getElementById("hc-login-submit");
        const showError = (message) => showAlert(errorBox, message || "Something went wrong.");
        const hideError = () => hideAlert(errorBox);
        form?.addEventListener("submit", async (event) => {
            event.preventDefault();
            hideError();
            submit.disabled = true;
            try {
                const response = await fetch("/api/helpdesk/session", {
                    method: "POST",
                    credentials: "same-origin",
                    headers: { "Content-Type": "application/json", "Accept": "application/json" },
                    body: JSON.stringify({
                        username: document.getElementById("hc-username").value.trim(),
                        password: document.getElementById("hc-password").value
                    })
                });
                const body = await readJSON(response);
                if (!response.ok || !body.success) {
                    showError(body.error || "Invalid credentials");
                    return;
                }
                window.location.replace(body.requires_password_change ? "/account/password" : "/");
            } catch (_) {
                showError("Cannot reach the helpdesk server.");
            } finally {
                submit.disabled = false;
            }
        });
        return;
    }

    const uploadedFiles = new WeakSet();
    function validateAttachments(input) {
        const files = Array.from(input.files || []);
        const maxBytes = Number(input.dataset.maxBytes);
        const maxTotal = Number(input.dataset.maxTotal);
        const maxCount = Number(input.dataset.maxCount);
        if (files.length > maxCount || files.some(file => file.size > maxBytes) || files.reduce((sum, file) => sum + file.size, 0) > maxTotal) {
            throw new Error("Attachment limits exceeded");
        }
    }
    async function uploadAttachments(ticketId, input) {
        validateAttachments(input);
        for (const file of Array.from(input.files || [])) {
            if (uploadedFiles.has(file)) continue;
            const form = new FormData();
            form.append("files", file);
            const response = await fetch(`/api/helpdesk/tickets/${encodeURIComponent(ticketId)}/attachments`, {
                method: "POST", credentials: "same-origin", headers: { "X-CSRF-Token": csrf }, body: form
            });
            const payload = await readJSON(response);
            if (!response.ok) throw new Error(payload.error || "Attachment upload failed; retry or select another file");
            uploadedFiles.add(file);
        }
        input.value = "";
    }

    if (page === "password") {
        const form = document.getElementById("hc-password-form");
        form.addEventListener("submit", async event => {
            event.preventDefault();
            const button = form.querySelector('button[type="submit"]');
            const password = document.getElementById("hc-new-password").value;
            if (password !== document.getElementById("hc-confirm-password").value) {
                showAlert(document.getElementById("hc-password-error"), "Passwords do not match"); return;
            }
            button.disabled = true;
            try {
                await apiFetch("POST", "/api/helpdesk/password", { current_password: document.getElementById("hc-current-password").value, password });
                form.reset(); window.location.replace("/login");
            } catch (error) { showAlert(document.getElementById("hc-password-error"), error.message); }
            finally { button.disabled = false; }
        });
        return;
    }

    if (page === "company-accounts") {
        const form = document.getElementById("hc-account-form");
        const errorBox = document.getElementById("hc-account-error");
        async function loadAccounts() {
            const payload = await apiFetch("GET", "/api/helpdesk/company/accounts");
            document.getElementById("hc-account-seats").textContent = `${payload.account_count} / ${payload.account_seat_limit || "unlimited"} account seats`;
            const list = document.getElementById("hc-account-list"); list.textContent = "";
            for (const account of payload.accounts || []) {
                const row = document.createElement("div"); row.className = "hc-card hc-card-pad";
                const title = document.createElement("strong"); title.textContent = `${account.first_name} ${account.last_name} (${account.username}) — ${account.company_role}`;
                row.append(title);
                if (account.username !== document.body.dataset.username) {
                    const password = document.createElement("input"); password.type = "password"; password.className = "hc-input";
                    password.placeholder = "New initial password"; password.setAttribute("aria-label", `New initial password for ${account.username}`);
                    password.autocomplete = "new-password"; password.maxLength = 200;
                    const reset = document.createElement("button"); reset.type = "button"; reset.className = "hc-button hc-button-ghost"; reset.textContent = "Reset password";
                    const disable = document.createElement("button"); disable.type = "button"; disable.className = "hc-button hc-button-ghost"; disable.textContent = "Disable account";
                    reset.addEventListener("click", async () => {
                        reset.disabled = true;
                        try { await apiFetch("POST", `/api/helpdesk/company/accounts/${account.user_id}/reset-password`, { password: password.value }); password.value = ""; reset.textContent = "Password reset"; }
                        catch (error) { showAlert(errorBox, error.message); }
                        finally { reset.disabled = false; }
                    });
                    disable.addEventListener("click", async () => {
                        if (!window.confirm(`Disable ${account.username}?`)) return;
                        disable.disabled = true;
                        try { await apiFetch("POST", `/api/helpdesk/company/accounts/${account.user_id}/disable`, {}); await loadAccounts(); }
                        catch (error) { showAlert(errorBox, error.message); disable.disabled = false; }
                    });
                    const first = document.createElement("input"); first.value = account.first_name; first.className = "hc-input"; first.maxLength = 100; first.setAttribute("aria-label", `First name for ${account.username}`);
                    const last = document.createElement("input"); last.value = account.last_name; last.className = "hc-input"; last.maxLength = 100; last.setAttribute("aria-label", `Last name for ${account.username}`);
                    const email = document.createElement("input"); email.value = account.email; email.type = "email"; email.className = "hc-input"; email.maxLength = 254; email.setAttribute("aria-label", `Email for ${account.username}`);
                    const save = document.createElement("button"); save.type = "button"; save.className = "hc-button hc-button-ghost"; save.textContent = "Save details";
                    save.addEventListener("click", async () => {
                        save.disabled = true;
                        try { await apiFetch("PUT", `/api/helpdesk/company/accounts/${account.user_id}`, { first_name: first.value, last_name: last.value, email: email.value }); await loadAccounts(); }
                        catch (error) { showAlert(errorBox, error.message); }
                        finally { save.disabled = false; }
                    });
                    row.append(first, last, email, save, password, reset, disable);
                }
                list.append(row);
            }
        }
        form.addEventListener("submit", async event => {
            event.preventDefault();
            const button = form.querySelector('button[type="submit"]'); button.disabled = true;
            try { await apiFetch("POST", "/api/helpdesk/company/accounts", Object.fromEntries(new FormData(form))); form.reset(); await loadAccounts(); }
            catch (error) { showAlert(errorBox, error.message); }
            finally { button.disabled = false; }
        });
        loadAccounts().catch(error => showAlert(errorBox, error.message));
        return;
    }

    /* ---------- overview ---------- */

    if (page === "overview") {
        const loading = document.getElementById("hc-recent-loading");
        const list = document.getElementById("hc-recent-list");
        const empty = document.getElementById("hc-recent-empty");
        const errorBox = document.getElementById("hc-recent-error");

        apiFetch("GET", "/api/helpdesk/tickets").then((payload) => {
            const tickets = Array.isArray(payload.tickets) ? payload.tickets : [];
            const now = new Date();
            document.getElementById("hc-kpi-open").textContent = String(tickets.filter((t) => t.status === "open").length);
            document.getElementById("hc-kpi-progress").textContent = String(tickets.filter((t) => t.status === "in_progress").length);
            document.getElementById("hc-kpi-resolved").textContent = String(tickets.filter((t) => t.status === "resolved" || t.status === "closed").length);
            if (loading) loading.hidden = true;
            if (!list) return;
            list.textContent = "";
            if (tickets.length === 0) {
                if (empty) empty.hidden = false;
                return;
            }
            const recent = tickets.slice(0, 5);
            for (const ticket of recent) list.appendChild(buildTicketRow(ticket, now));
        }).catch((error) => {
            if (loading) loading.hidden = true;
            if (error && error.message === "Session expired") return;
            showAlert(errorBox, "Could not load your tickets right now.");
        });
        return;
    }

    /* ---------- tickets list ---------- */

    if (page === "tickets") {
        const loading = document.getElementById("hc-ticket-loading");
        const list = document.getElementById("hc-ticket-list");
        const empty = document.getElementById("hc-ticket-empty");
        const errorBox = document.getElementById("hc-ticket-error");
        const search = document.getElementById("hc-ticket-search");
        const tabs = Array.from(document.querySelectorAll("#hc-ticket-tabs .hc-tab"));
        let tickets = [];
        let activeTab = "all";
        let query = "";

        function matchesTab(ticket) {
            switch (activeTab) {
                case "open": return ticket.status === "open";
                case "in_progress": return ticket.status === "in_progress";
                case "resolved": return ticket.status === "resolved" || ticket.status === "closed";
                default: return true;
            }
        }

        function matchesQuery(ticket) {
            if (!query) return true;
            const haystack = `${ticket.title || ""} ${ticket.description || ""} #${ticket.id}`.toLowerCase();
            return haystack.includes(query);
        }

        function render() {
            if (!list) return;
            const now = new Date();
            const visible = tickets.filter((ticket) => matchesTab(ticket) && matchesQuery(ticket));
            list.textContent = "";
            if (visible.length === 0) {
                if (empty) empty.hidden = false;
                return;
            }
            if (empty) empty.hidden = true;
            for (const ticket of visible) list.appendChild(buildTicketRow(ticket, now));
        }

        function refreshTickets(silent) {
            return apiFetch("GET", "/api/helpdesk/tickets").then((payload) => {
                tickets = Array.isArray(payload.tickets) ? payload.tickets : [];
                if (loading) loading.hidden = true;
                if (tickets.length === 0) {
                    if (list) list.textContent = "";
                    if (empty) empty.hidden = false;
                    return;
                }
                render();
            }).catch((error) => {
                if (silent) return;
                if (loading) loading.hidden = true;
                if (error && error.message === "Session expired") return;
                showAlert(errorBox, "Could not load your tickets right now.");
            });
        }

        for (const tab of tabs) {
            tab.addEventListener("click", () => {
                activeTab = tab.dataset.tab || "all";
                for (const other of tabs) {
                    const active = other === tab;
                    other.classList.toggle("is-active", active);
                    other.setAttribute("aria-selected", active ? "true" : "false");
                }
                render();
            });
        }

        search?.addEventListener("input", () => {
            query = search.value.trim().toLowerCase();
            render();
        });

        refreshTickets(false);

        let socket = null;
        if (typeof connectHelpdeskEvents === "function") {
            socket = connectHelpdeskEvents({
                onMessage(data) {
                    if (!data || !data.message || data.message.is_internal) return;
                    const id = String(data.ticket_id);
                    const existing = tickets.find((ticket) => String(ticket.id) === id);
                    if (existing) {
                        existing.updated_at = data.message.created_at || existing.updated_at;
                        existing.has_unread = true;
                    }
                    liveUnread.add(id);
                    render();
                },
                onOpen(reconnected) {
                    if (reconnected) refreshTickets(true);
                }
            });
        }
        window.setInterval(() => {
            if (!socket || !socket.isConnected()) refreshTickets(true);
        }, 8000);
        return;
    }

    /* ---------- new ticket ---------- */

    if (page === "ticket-new") {
        const form = document.getElementById("hc-ticket-form");
        const errorBox = document.getElementById("hc-form-error");
        const submit = document.getElementById("hc-ticket-submit");
        const description = document.getElementById("hc-ticket-description");
        const counter = document.getElementById("hc-desc-count");

        let createdTicket = null;
        description?.addEventListener("input", () => {
            if (counter) counter.textContent = String(description.value.length);
        });

        form?.addEventListener("submit", async (event) => {
            event.preventDefault();
            hideAlert(errorBox);
            const title = (document.getElementById("hc-ticket-title").value || "").trim();
            const body = (description?.value || "").trim();
            const category = document.getElementById("hc-ticket-category").value || "general";
            if (!title) {
                showAlert(errorBox, "Subject is required.");
                return;
            }
            if (!body) {
                showAlert(errorBox, "Description is required.");
                return;
            }
            submit.disabled = true;
            try {
                const from = document.getElementById("hc-preferred-from").value;
                const to = document.getElementById("hc-preferred-to").value;
                if ((from || to) && (!from || !to || new Date(to) <= new Date(from))) throw new Error("Preferred help time is invalid");
                validateAttachments(document.getElementById("hc-attachments"));
                if (!createdTicket) {
                    const payload = await apiFetch("POST", "/api/helpdesk/tickets", {
                        title, description: body, category,
                        preferred_from: from ? new Date(from).toISOString() : "",
                        preferred_to: to ? new Date(to).toISOString() : ""
                    });
                    createdTicket = payload.ticket;
                    submit.textContent = "Retry attachment upload";
                }
                await uploadAttachments(createdTicket.id, document.getElementById("hc-attachments"));
                window.location.replace(`/tickets/${encodeURIComponent(createdTicket.id)}`);
            } catch (error) {
                if (error && error.message === "Session expired") return;
                showAlert(errorBox, error.message || "Could not create the ticket.");
                submit.disabled = false;
            }
        });
        return;
    }

    /* ---------- ticket detail ---------- */

    if (page === "ticket-detail") {
        const ticketId = document.body.dataset.ticketId;
        const loading = document.getElementById("hc-detail-loading");
        const detail = document.getElementById("hc-detail");
        const errorBox = document.getElementById("hc-detail-error");
        const commentsBox = document.getElementById("hc-comments");
        const commentsEmpty = document.getElementById("hc-comments-empty");
        const commentForm = document.getElementById("hc-comment-form");
        const commentBody = document.getElementById("hc-comment-body");
        const commentSubmit = document.getElementById("hc-comment-submit");
        const commentError = document.getElementById("hc-comment-error");
        const replyNote = document.getElementById("hc-reply-note");
        const chatStatus = document.getElementById("hc-chat-status");
        const username = currentUsername;

        let currentTicket = null;
        let comments = [];
        let pendingUnread = false;
        let initialLoad = null;

        function setChatStatus(state) {
            if (!chatStatus) return;
            if (state === "live") {
                chatStatus.textContent = "Live";
                chatStatus.classList.add("is-live");
            } else {
                chatStatus.textContent = "Refreshing…";
                chatStatus.classList.remove("is-live");
            }
        }

        function mergeComments(list) {
            const seen = new Set();
            const merged = [];
            for (const comment of list || []) {
                if (!comment || comment.is_internal) continue;
                const key = comment.public_id || ("id:" + comment.id);
                if (seen.has(key)) continue;
                seen.add(key);
                merged.push(comment);
            }
            merged.sort((a, b) => {
                const byTime = String(a.created_at || "").localeCompare(String(b.created_at || ""));
                if (byTime !== 0) return byTime;
                return (Number(a.id) || 0) - (Number(b.id) || 0);
            });
            comments = merged;
        }

        function renderThread() {
            if (!commentsBox) return;
            commentsBox.textContent = "";
            if (!comments || comments.length === 0) {
                if (commentsEmpty) commentsEmpty.hidden = false;
                return;
            }
            if (commentsEmpty) commentsEmpty.hidden = true;
            for (const comment of comments) {
                const isOwn = comment.author === username;
                const isSupport = comment.author_kind === "agent" || (!isOwn && comment.author_kind !== "customer");
                const item = document.createElement("article");
                item.className = "hc-thread-item" + (isOwn ? " is-own" : "") + (isSupport ? " is-support" : "");
                if (comment.public_id) item.dataset.publicId = comment.public_id;
                const head = document.createElement("div");
                head.className = "hc-thread-head";
                const authorWrap = document.createElement("span");
                const author = document.createElement("span");
                author.className = "hc-thread-author";
                author.textContent = isOwn ? "You" : (comment.author || (isSupport ? "Support" : "Customer"));
                const role = document.createElement("span");
                role.className = "hc-thread-role";
                role.textContent = isSupport ? "Support" : "Customer";
                authorWrap.appendChild(author);
                authorWrap.appendChild(role);
                const time = document.createElement("span");
                time.className = "hc-thread-time";
                time.textContent = formatDate(comment.created_at);
                head.appendChild(authorWrap);
                head.appendChild(time);
                const body = document.createElement("div");
                body.className = "hc-thread-body";
                body.textContent = comment.body || "";
                item.appendChild(head);
                item.appendChild(body);
                commentsBox.appendChild(item);
            }
        }

        function clearUnread() {
            pendingUnread = false;
            if (document.title.startsWith("New message · ")) {
                document.title = document.title.slice("New message · ".length);
            }
        }

        function markVisibleSeen() {
            if (!document.hidden) {
                markTicketSeen(currentTicket);
                clearUnread();
            }
        }

        function applyTicket(ticket) {
            const now = new Date();
            currentTicket = ticket;
            document.getElementById("hc-ticket-id").textContent = `#${ticket.id}`;
            document.getElementById("hc-breadcrumb-ticket").textContent = `Ticket #${ticket.id}`;
            document.getElementById("hc-ticket-title").textContent = ticket.title || "Untitled";

            const status = document.getElementById("hc-ticket-status");
            status.className = `hc-badge ${ticket.status}`;
            status.textContent = statusLabel(ticket.status);

            document.getElementById("hc-ticket-category").textContent = categoryLabel(ticket.category);
            document.getElementById("hc-ticket-priority").textContent = `${priorityLabel(ticket.priority)} priority`;
            document.getElementById("hc-ticket-updated").textContent = `Updated ${formatDate(ticket.updated_at || ticket.created_at)}`;
            document.getElementById("hc-ticket-description").textContent = ticket.description || "No description provided.";

            document.getElementById("hc-prop-status").textContent = statusLabel(ticket.status);
            document.getElementById("hc-prop-priority").textContent = priorityLabel(ticket.priority);
            document.getElementById("hc-prop-category").textContent = categoryLabel(ticket.category);
            document.getElementById("hc-prop-preferred").textContent = ticket.preferred_from ? `${formatDate(ticket.preferred_from)} – ${formatDate(ticket.preferred_to)}` : "Not specified";
            document.getElementById("hc-prop-created").textContent = formatDate(ticket.created_at);
            document.getElementById("hc-prop-updated").textContent = formatDate(ticket.updated_at);
            const sla = slaInfo(ticket, now);
            document.getElementById("hc-prop-sla").textContent = sla ? sla.text : "—";

            const readOnly = ticket.status === "closed" || ticket.status === "resolved";
            if (commentBody) commentBody.disabled = readOnly;
            if (commentSubmit) {
                commentSubmit.disabled = readOnly;
                commentSubmit.hidden = readOnly;
            }
            if (replyNote) {
                if (ticket.status === "closed") replyNote.textContent = "This ticket is closed. Create a new ticket if you still need help.";
                else if (ticket.status === "resolved") replyNote.textContent = "This ticket is resolved. Replies are disabled.";
                else replyNote.textContent = "Replies are visible to the support team.";
            }
            detail.hidden = false;
            markVisibleSeen();
        }

        async function loadAttachments() {
            const payload = await apiFetch("GET", `/api/helpdesk/tickets/${encodeURIComponent(ticketId)}/attachments`);
            const list = document.getElementById("hc-attachment-list");
            list.textContent = "";
            for (const attachment of payload.attachments || []) {
                const item = document.createElement("li");
                const link = document.createElement("a");
                link.href = `/api/helpdesk/attachments/${encodeURIComponent(attachment.public_id)}`;
                link.textContent = `${attachment.filename} (${attachment.size_bytes} bytes)`;
                item.append(link); list.append(item);
            }
        }
        loadAttachments().catch(error => showAlert(document.getElementById("hc-attachment-error"), error.message));
        document.getElementById("hc-attachment-form").addEventListener("submit", async event => {
            event.preventDefault();
            const button = event.target.querySelector('button[type="submit"]');
            button.disabled = true;
            try { await uploadAttachments(ticketId, document.getElementById("hc-attachments")); await loadAttachments(); }
            catch (error) { showAlert(document.getElementById("hc-attachment-error"), error.message); }
            finally { button.disabled = false; }
        });

        async function refreshDetail(options) {
            try {
                const payload = await apiFetch("GET", `/api/helpdesk/tickets/${encodeURIComponent(ticketId)}`);
                if (loading) loading.hidden = true;
                if (!payload.ticket) {
                    if (!(options && options.silent)) showAlert(errorBox, "Ticket not found.");
                    return;
                }
                applyTicket(payload.ticket);
                mergeComments(Array.isArray(payload.comments) ? payload.comments : []);
                renderThread();
            } catch (error) {
                if (loading) loading.hidden = true;
                if (options && options.silent) return;
                if (error && error.message === "Session expired") return;
                showAlert(errorBox, error && error.status === 404 ? "Ticket not found." : "Could not load this ticket right now.");
            }
        }

        initialLoad = refreshDetail();

        const socket = connectHelpdeskEvents({
            onStatus(state) { setChatStatus(state); },
            onOpen(reconnected) {
                setChatStatus("live");
                if (reconnected) refreshDetail({ silent: true });
            },
            onMessage(data) {
                if (!data || data.type !== "ticket_chat" || !data.message || data.message.is_internal) return;
                if (Number(data.ticket_id) !== Number(ticketId)) return;
                const message = data.message;
                const key = message.public_id || ("id:" + message.id);
                if (comments.some((comment) => (comment.public_id || ("id:" + comment.id)) === key)) return;
                comments = comments.concat([message]);
                renderThread();
                if (currentTicket && message.created_at) {
                    currentTicket.updated_at = message.created_at;
                }
                if (document.hidden && message.author_kind === "agent") {
                    pendingUnread = true;
                    if (!document.title.startsWith("New message · ")) document.title = "New message · " + document.title;
                } else {
                    markVisibleSeen();
                }
            }
        });

        document.addEventListener("visibilitychange", () => {
            if (!document.hidden) {
                markVisibleSeen();
                if (!socket.isConnected()) refreshDetail({ silent: true });
            }
        });
        window.addEventListener("focus", markVisibleSeen);

        window.setInterval(() => {
            if (!socket.isConnected()) refreshDetail({ silent: true });
        }, 4000);

        commentForm?.addEventListener("submit", async (event) => {
            event.preventDefault();
            hideAlert(commentError);
            const message = (commentBody?.value || "").trim();
            if (!message) {
                showAlert(commentError, "Write a message first.");
                return;
            }
            commentSubmit.disabled = true;
            try {
                await initialLoad;
                await apiFetch("POST", `/api/helpdesk/tickets/${encodeURIComponent(ticketId)}/comments`, { body: message });
                commentBody.value = "";
                await refreshDetail({ silent: true });
            } catch (error) {
                if (error && error.message === "Session expired") return;
                showAlert(commentError, error.message || "Could not send the reply.");
            } finally {
                commentSubmit.disabled = !!currentTicket && (currentTicket.status === "closed" || currentTicket.status === "resolved");
            }
        });
    }
})();
