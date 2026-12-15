/**
 * Any module's ontology (the workspace's contracts/ontology), from a React app. It has the Go client's operations
 * (t10-modkit/ontology/client) with the same names and meaning, held to the same recorded answers. In a browser every
 * call goes through Workbench's /api/modules/{id} proxy or the app's own /api, so the page holds no t10 token.
 * It names no module: which modules exist comes from configuration.
 */
import { ApiError } from "./api.ts";

export type Kind = "string" | "text" | "integer" | "decimal" | "money_fen" | "boolean" | "date" | "timestamp" | "enum" | "ref";
export type Tier = "never" | "propose" | "undoable";

export interface Property {
	type: Kind;
	name?: string;
	name_zh?: string;
	values?: string[];
	to?: string;
	sensitivity?: "contact" | "identity" | "personal";
	derived?: boolean;
	sources?: boolean;
	/** What it means, in English, for agents. */
	description?: string;
	/** On a tenant property: the value of its type's variant_by property that the objects carrying it have. */
	variant?: string;
}

export interface Param extends Omit<Property, "derived" | "sources" | "variant"> {
	required?: boolean;
	label?: boolean;
	/** The enum property of the action's type whose transitions this parameter picks: its values are their IDs. */
	transition?: string;
}

/** One declared change of an enum property, from any of `from` to `to`, on objects of `variant` (every variant when absent). */
export interface Transition {
	id: string;
	label?: string;
	label_zh?: string;
	from: string[];
	to: string;
	variant?: string;
	/** "never": only people take it. */
	agent?: "never";
}

export interface Link {
	to: string;
	many: boolean;
	name?: string;
	name_zh?: string;
	properties?: Record<string, Property>;
}

export interface ObjectType {
	label: string;
	label_zh: string;
	description?: string;
	title: string;
	implements: string[];
	properties: Record<string, Property>;
	links: Record<string, Link>;
	/** The string and text properties a search's q matches. */
	text_search?: string[];
	/** The enum property that says which tenant properties (by their variant) an object carries. */
	variant_by?: string;
	/** A fixed lifecycle: the transitions of its enum properties, by property. */
	transitions?: Record<string, Transition[]>;
	/** The filter operators and combinations its search takes: eq, in, lt, gt, contains and and, plus any of ne, not_in, exists and or. */
	filter_ops?: string[];
	/** A search on it may count by an enum or boolean property (count_by). */
	count_by?: boolean;
}

export interface ActionType {
	label: string;
	label_zh: string;
	description?: string;
	on?: string;
	params: Record<string, Param>;
	permission: string;
	idempotent: boolean;
	undo: boolean;
	undo_window?: number;
	agent: Tier;
	/** The state it needs of the object: a core enum property and the values it needs (in) or can't have (not_in). */
	when?: When;
	/** Only in an agent's describe: whether this agent may apply it now with <prefix>_act. */
	agent_applies?: boolean;
}

export interface When {
	property: string;
	in?: string[];
	not_in?: string[];
}

/** What a declared when needs of an object: the property, the value it has (is), and in or not_in. */
export interface Needs extends When {
	is: unknown;
}

/** One enum value in one variant (empty for every variant), with its labels there. */
export interface ValueInfo {
	value: string;
	variant?: string;
	label?: string;
	label_zh?: string;
}

export interface TenantLayer {
	revision: number;
	/** Parts of the tenant's configuration broke a rule and were left out. */
	partial?: boolean;
	object_types?: Record<string, { values?: Record<string, string[]>; value_info?: Record<string, ValueInfo[]>; transitions?: Record<string, Transition[]>; properties?: Record<string, Property>; links?: Record<string, { values?: Record<string, string[]>; properties?: Record<string, Property> }> }>;
	action_types?: Record<string, { values: Record<string, string[]> }>;
}

export interface Descriptor {
	module: string;
	version: number;
	object_types: Record<string, ObjectType>;
	action_types: Record<string, ActionType>;
	restricted: string[];
	interfaces: string[];
	events: Record<string, { on: string }>;
	tenant: TenantLayer;
}

export interface ActionState {
	action: string;
	allowed: boolean;
	reason?: string;
	/** On an allowed action: for an enum parameter, the values that can be taken on this object now. */
	open?: Record<string, string[]>;
	/** On an action its when refuses: what it needs. */
	needs?: Needs;
}

export interface ObjectAnswer {
	ref: string;
	type: string;
	title: string;
	revision: number;
	properties: Record<string, unknown>;
	actions: ActionState[];
	link?: Record<string, unknown>;
	sources?: Record<string, string[]>;
	/** Names of the objects its reference properties point at, where the module can name them. */
	titles?: Record<string, string>;
}

export interface ResolvedObject {
	ref: string;
	type: string;
	title: string;
	actions: ActionState[];
}

export interface SearchAnswer {
	objects: ObjectAnswer[];
	next_cursor?: string;
	/** How many match in the caller's scope, whatever the page, up to 1,000; total_capped says there are more. */
	total?: number;
	total_capped?: boolean;
	/** With count_by: the matches with each value, and value null for those with none, each up to 1,000. */
	counts?: { value: string | boolean | null; count: number; capped?: boolean }[];
}

export interface FieldError {
	param: string;
	code: string;
	/** On wrong_type: the parameter's type and format. */
	expected?: string;
	/** On not_allowed, the values that would fit; on unknown, the action's parameters. At most 50, allowed_capped when there are more. */
	allowed?: string[];
	allowed_capped?: boolean;
	/** On stale_revision: the object's current revision. */
	revision?: number;
	/** On wrong_state from a declared when: what it needs. */
	needs?: Needs;
}

/** What a refusal carries beside its status and code. */
export interface RefusalDetails {
	errors?: FieldError[];
	/** On stale_revision: the object's current revision. */
	revision?: number;
	/** On wrong_state from a declared when: what it needs. */
	needs?: Needs;
	/** For an unknown type, action, link or property: the known names. */
	allowed?: string[];
	allowed_capped?: boolean;
}

/** A module's refusal, with its details. */
export type OntologyError = ApiError & RefusalDetails;

export interface ActionRequest {
	object?: string;
	revision?: number;
	params?: Record<string, unknown>;
}

export interface ApplyAnswer {
	object: ObjectAnswer | null;
	undo?: { id: string; expires_at: string };
}

export interface Proposal {
	id: string;
	action: string;
	object?: string;
	/** The object's revision when the draft was made: confirming after it changed is 409 stale_revision. */
	revision?: number;
	params: Record<string, unknown>;
	agent: string;
	created_at: string;
	expires_at: string;
	/** The batch it was drafted in, confirmed or dismissed together or one by one. */
	group?: ProposalGroup;
}

/** A batch of drafts an agent made in one call. */
export interface ProposalGroup {
	id: string;
	title: string;
}

/** One draft's outcome when its group is confirmed: the applied object, or the refusal it got, after which it stays open. */
export interface GroupResult {
	proposal: string;
	object?: ObjectAnswer | null;
	error?: { code: string; message?: string; errors?: unknown[]; revision?: number; needs?: unknown };
}

/** An applied action the person can still undo, until expires_at. agent is set when an agent applied it with its _act tool. */
export interface Undoable {
	id: string;
	action: string;
	object?: string;
	agent?: string;
	created_at: string;
	expires_at: string;
}

/**
 * Something an agent applied for the person with its _act tool, in the last 7 days, whether or not it can be undone.
 * undo_id and undo_expires_at are there while it can still be undone; undone_at, when its undo finished, once it was
 * undone (never with undo_id).
 */
export interface Done {
	id: string;
	action: string;
	object?: string;
	agent: string;
	created_at: string;
	undo_id?: string;
	undo_expires_at?: string;
	undone_at?: string;
}

export interface ConfirmRequest {
	params?: Record<string, unknown>;
	revision?: number;
}

/** One configured module: its ID and the base its routes are under, such as /api/modules/property. */
export interface ModuleEndpoint {
	id: string;
	url: string;
}

export interface Loaded {
	descriptors: Record<string, Descriptor>;
	/** The modules that didn't answer. */
	unavailable: string[];
	/** The loaded modules whose manifest lists auto_apply: a person may let their assistant apply its actions, and it serves done(). */
	autoApply: string[];
}

export interface Resolved {
	objects: ResolvedObject[];
	/** The modules that are absent, have no ontology or didn't answer. */
	unresolved: string[];
}

/** Workbench's proxy for each module the backend lists. */
export function workbenchModules(ids: string[]): ModuleEndpoint[] {
	return ids.map((id) => ({ id, url: `/api/modules/${encodeURIComponent(id)}` }));
}

export function splitRef(ref: string): { module: string; type: string; id: string } | undefined {
	const first = ref.indexOf(":");
	const second = ref.indexOf(":", first + 1);
	if (first <= 0 || second <= first + 1 || second === ref.length - 1) return undefined;
	return { module: ref.slice(0, first), type: ref.slice(first + 1, second), id: ref.slice(second + 1) };
}

const MAX_LIMIT = 100;

type Fetch = (input: string, init?: RequestInit) => Promise<Response>;

export interface ClientOptions {
	modules: ModuleEndpoint[];
	/** The manifest api_versions it supports; 1 by default. */
	versions?: number[];
	/** fetch, by default the browser's, with the cookie. */
	fetch?: Fetch;
}

export class OntologyClient {
	private readonly options: ClientOptions;
	private loaded = new Map<string, ModuleEndpoint>();

	constructor(options: ClientOptions) {
		this.options = options;
	}

	private async call<T>(module: ModuleEndpoint, method: string, path: string, body?: unknown, headers: Record<string, string> = {}): Promise<T> {
		const doFetch = this.options.fetch ?? ((input, init) => fetch(input, { credentials: "same-origin", ...init }));
		const init: RequestInit = { method, headers: { ...headers } };
		if (body !== undefined) {
			init.body = JSON.stringify(body);
			(init.headers as Record<string, string>)["content-type"] = "application/json";
		}
		const response = await doFetch(module.url.replace(/\/+$/, "") + path, init);
		const text = await response.text();
		if (response.status >= 300) {
			let error: { error?: string; message?: string } & RefusalDetails = {};
			try {
				error = JSON.parse(text);
			} catch {
				// The code below says it.
			}
			const details: RefusalDetails = {};
			for (const key of ["errors", "revision", "needs", "allowed", "allowed_capped"] as const) if (error[key] !== undefined) (details as Record<string, unknown>)[key] = error[key];
			throw Object.assign(new ApiError(response.status, error.error ?? "unavailable", error.message ?? response.statusText), details);
		}
		return (text === "" ? undefined : JSON.parse(text)) as T;
	}

	private module(id: string): ModuleEndpoint {
		const module = this.loaded.get(id);
		if (module === undefined) throw new ApiError(404, "unknown_module", `no loaded module ${id} has an ontology`);
		return module;
	}

	private byRef(ref: string): { module: ModuleEndpoint; type: string; id: string } {
		const parts = splitRef(ref);
		if (parts === undefined) throw new ApiError(400, "invalid_request", "not a reference");
		return { module: this.module(parts.module), type: parts.type, id: parts.id };
	}

	/** Reads each manifest, and the descriptor of each module that lists ontology with a supported api_version. */
	async load(): Promise<Loaded> {
		const versions = this.options.versions ?? [1];
		const out: Loaded = { descriptors: {}, unavailable: [], autoApply: [] };
		const loaded = new Map<string, ModuleEndpoint>();
		for (const module of this.options.modules) {
			let manifest: { api_version?: number; features?: string[] };
			try {
				manifest = await this.call(module, "GET", "/v1/module");
			} catch {
				out.unavailable.push(module.id);
				continue;
			}
			if (!(manifest.features ?? []).includes("ontology") || !versions.includes(manifest.api_version ?? 0)) continue;
			try {
				out.descriptors[module.id] = await this.call<Descriptor>(module, "GET", "/v1/ontology");
				loaded.set(module.id, module);
				if ((manifest.features ?? []).includes("auto_apply")) out.autoApply.push(module.id);
			} catch {
				out.unavailable.push(module.id);
			}
		}
		this.loaded = loaded;
		return out;
	}

	describe(module: string): Promise<Descriptor> {
		return this.call(this.module(module), "GET", "/v1/ontology");
	}

	search(module: string, type: string, query: Record<string, unknown> = {}): Promise<SearchAnswer> {
		return this.call(this.module(module), "POST", `/v1/objects/${encodeURIComponent(type)}/search`, query);
	}

	get(ref: string, sources?: string): Promise<ObjectAnswer> {
		const { module, type, id } = this.byRef(ref);
		const query = sources ? `?sources=${encodeURIComponent(sources)}` : "";
		return this.call(module, "GET", `/v1/objects/${encodeURIComponent(type)}/${encodeURIComponent(id)}${query}`);
	}

	links(ref: string, link: string, limit?: number, cursor?: string): Promise<SearchAnswer> {
		const { module, type, id } = this.byRef(ref);
		const query = new URLSearchParams();
		if (cursor) query.set("cursor", cursor);
		if (limit) query.set("limit", String(limit));
		query.sort();
		const suffix = query.size > 0 ? `?${query}` : "";
		return this.call(module, "GET", `/v1/objects/${encodeURIComponent(type)}/${encodeURIComponent(id)}/links/${encodeURIComponent(link)}${suffix}`);
	}

	/** Groups references by module, asks each module once, and merges the answers in the order given. */
	async resolve(refs: string[]): Promise<Resolved> {
		const groups = new Map<string, string[]>();
		for (const ref of refs) {
			const parts = splitRef(ref);
			if (parts === undefined) continue;
			groups.set(parts.module, [...(groups.get(parts.module) ?? []), ref]);
		}
		const found = new Map<string, ResolvedObject>();
		const out: Resolved = { objects: [], unresolved: [] };
		for (const [id, group] of groups) {
			const module = this.loaded.get(id);
			if (module === undefined) {
				out.unresolved.push(id);
				continue;
			}
			try {
				for (let start = 0; start < group.length; start += MAX_LIMIT) {
					const answer = await this.call<{ objects: ResolvedObject[] }>(module, "POST", "/v1/objects/resolve", { refs: group.slice(start, start + MAX_LIMIT) });
					for (const object of answer.objects) found.set(object.ref, object);
				}
			} catch {
				out.unresolved.push(id);
			}
		}
		for (const ref of refs) {
			const object = found.get(ref);
			if (object !== undefined) {
				out.objects.push(object);
				found.delete(ref);
			}
		}
		return out;
	}

	validate(module: string, action: string, request: ActionRequest): Promise<{ valid: boolean; errors: FieldError[] }> {
		return this.call(this.module(module), "POST", `/v1/actions/${encodeURIComponent(action)}/validate`, request);
	}

	/** key is the Idempotency-Key an idempotent action needs. */
	apply(module: string, action: string, request: ActionRequest, key?: string): Promise<ApplyAnswer> {
		return this.call(this.module(module), "POST", `/v1/actions/${encodeURIComponent(action)}/apply`, request, key ? { "idempotency-key": key } : {});
	}

	undo(module: string, id: string): Promise<ApplyAnswer> {
		return this.call(this.module(module), "POST", `/v1/undo/${encodeURIComponent(id)}`, {});
	}

	/** The person's applied actions in a module that can still be undone, newest first. */
	async undos(module: string): Promise<Undoable[]> {
		return (await this.call<{ undo: Undoable[] }>(this.module(module), "GET", "/v1/undo")).undo;
	}

	/** What agents applied for the person in a module that lists auto_apply, newest first. */
	async done(module: string): Promise<Done[]> {
		return (await this.call<{ done: Done[] }>(this.module(module), "GET", "/v1/done")).done;
	}

	async proposals(module: string): Promise<Proposal[]> {
		return (await this.call<{ proposals: Proposal[] }>(this.module(module), "GET", "/v1/proposals")).proposals;
	}

	confirm(module: string, id: string, body: ConfirmRequest = {}): Promise<ApplyAnswer> {
		return this.call(this.module(module), "POST", `/v1/proposals/${encodeURIComponent(id)}/confirm`, body);
	}

	async dismiss(module: string, id: string): Promise<void> {
		await this.call(this.module(module), "POST", `/v1/proposals/${encodeURIComponent(id)}/dismiss`, {});
	}

	/** Confirms a group's open drafts one after another; a refused one stays open, with its refusal in the results. */
	async confirmGroup(module: string, id: string): Promise<GroupResult[]> {
		return (await this.call<{ results: GroupResult[] }>(this.module(module), "POST", `/v1/proposals/groups/${encodeURIComponent(id)}/confirm`, {})).results;
	}

	/** Dismisses a group's open drafts, answering their IDs. */
	async dismissGroup(module: string, id: string): Promise<string[]> {
		return (await this.call<{ dismissed: string[] }>(this.module(module), "POST", `/v1/proposals/groups/${encodeURIComponent(id)}/dismiss`, {})).dismissed;
	}
}

// What the components draw, as plain functions, so they're tested without a browser.

type Language = "en" | "zh";

export function typeLabel(d: Descriptor, type: string, language: Language): string {
	const t = d.object_types[type];
	if (t === undefined) return type;
	return language === "zh" ? t.label_zh : t.label;
}

export function actionLabel(d: Descriptor, action: string, language: Language): string {
	const a = d.action_types[action];
	if (a === undefined) return action;
	return language === "zh" ? a.label_zh : a.label;
}

/** A type's properties with its tenant layer's, as the Go client's Descriptor.Properties. */
export function propertiesOf(d: Descriptor, type: string): Record<string, Property> {
	const layer = d.tenant.object_types?.[type];
	const out: Record<string, Property> = { ...(d.object_types[type]?.properties ?? {}), ...(layer?.properties ?? {}) };
	for (const [name, values] of Object.entries(layer?.values ?? {})) {
		const p = out[name];
		if (p !== undefined) out[name] = { ...p, values: [...new Set([...(p.values ?? []), ...values])] };
	}
	return out;
}

/** An action's parameters with the values its tenant layer adds; a transition parameter's are its transitions' IDs. */
export function paramsOf(d: Descriptor, action: string): Record<string, Param> {
	const out: Record<string, Param> = {};
	const on = d.action_types[action]?.on;
	for (const [name, p] of Object.entries(d.action_types[action]?.params ?? {})) {
		const added = p.transition !== undefined && on !== undefined ? transitionsOf(d, on, p.transition).map((t) => t.id) : (d.tenant.action_types?.[action]?.values[name] ?? []);
		out[name] = added.length > 0 ? { ...p, values: [...new Set([...(p.values ?? []), ...added])] } : p;
	}
	return out;
}

export function propertyLabel(p: Property | Param | undefined, name: string, language: Language): string {
	if (p === undefined) return name;
	return (language === "zh" ? p.name_zh : p.name) ?? p.name ?? name;
}

/** A value as text: fen as yuan, timestamps in the reader's language; a reference is its reference. */
export function formatValue(p: Property | undefined, value: unknown, language: Language): string {
	if (value === null || value === undefined) return "";
	const tag = language === "zh" ? "zh-CN" : "en";
	switch (p?.type) {
		case "money_fen":
			return typeof value === "number" ? new Intl.NumberFormat(tag, { style: "currency", currency: "CNY" }).format(value / 100) : String(value);
		case "timestamp":
			return typeof value === "string" && !Number.isNaN(Date.parse(value)) ? new Intl.DateTimeFormat(tag, { dateStyle: "medium", timeStyle: "short", timeZone: "UTC" }).format(new Date(value)) : String(value);
		case "boolean":
			return value === true ? "✓" : "—";
		default:
			return typeof value === "object" ? JSON.stringify(value) : String(value);
	}
}

/** Only the actions the module says are allowed now; the module still refuses on apply. */
export function allowedActions(object: { actions: ActionState[] }): string[] {
	return object.actions.filter((a) => a.allowed).map((a) => a.action);
}

/** The values a parameter can take on an object now, when its entry for the action lists them. */
export function openValues(object: { actions: ActionState[] } | undefined, action: string, param: string): string[] | undefined {
	return object?.actions.find((a) => a.action === action && a.allowed)?.open?.[param];
}

/**
 * An enum value's label from the type's value_info, preferring the object's variant's entry, else the value itself. A
 * parameter's values are often a property's under another name, such as a stage's under `to`, so every property of
 * the type is looked in, the parameter's own name first.
 */
export function valueLabel(d: Descriptor, type: string | undefined, name: string, value: string, variant: string | undefined, language: Language): string {
	const info = type === undefined ? undefined : d.tenant.object_types?.[type]?.value_info;
	if (info === undefined) return value;
	const lists = [info[name] ?? [], ...Object.entries(info).filter(([k]) => k !== name).map(([, v]) => v)];
	for (const list of lists) {
		const entries = list.filter((e) => e.value === value);
		const entry = entries.find((e) => e.variant === variant) ?? entries.find((e) => !e.variant) ?? entries[0];
		if (entry === undefined) continue;
		return (language === "zh" ? entry.label_zh : entry.label) ?? entry.label ?? value;
	}
	return value;
}

/** A type's transitions of a property, the core's then the tenant layer's. */
export function transitionsOf(d: Descriptor, type: string, property: string): Transition[] {
	return [...(d.object_types[type]?.transitions?.[property] ?? []), ...(d.tenant.object_types?.[type]?.transitions?.[property] ?? [])];
}

/**
 * The choices a form offers for an enum parameter: the object's open values when it lists them, else the declared
 * ones, labelled. A transition parameter's are its open transitions, labelled with the transitions' own labels.
 */
export function paramChoices(d: Descriptor, action: string, name: string, object: ObjectAnswer | undefined, language: Language): { value: string; label: string }[] {
	const p = paramsOf(d, action)[name];
	const values = openValues(object, action, name) ?? p?.values ?? [];
	const type = d.action_types[action]?.on;
	const variantBy = type === undefined ? undefined : d.object_types[type]?.variant_by;
	const variant = variantBy === undefined ? undefined : (object?.properties[variantBy] as string | undefined);
	if (p?.transition !== undefined && type !== undefined) {
		const all = transitionsOf(d, type, p.transition);
		return values.map((value) => {
			const t = all.find((x) => x.id === value && (x.variant === undefined || x.variant === variant)) ?? all.find((x) => x.id === value);
			return { value, label: (language === "zh" ? t?.label_zh : t?.label) ?? t?.label ?? value };
		});
	}
	return values.map((value) => ({ value, label: valueLabel(d, type, name, value, variant, language) }));
}

/** A form value as the parameter's type, or undefined when the field is empty. */
export function paramValue(p: Param, raw: string): unknown {
	const text = raw.trim();
	if (text === "") return undefined;
	switch (p.type) {
		case "integer":
		case "money_fen":
			return Number.isInteger(Number(text)) ? Number(text) : text;
		case "boolean":
			return text === "true";
		case "timestamp":
			return Number.isNaN(Date.parse(text)) ? text : new Date(text).toISOString().replace(/\.000Z$/, "Z");
		default:
			return text;
	}
}
