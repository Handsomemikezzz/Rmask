export namespace engine {
	
	export class Segment {
	    text: string;
	    item: number;
	
	    static createFrom(source: any = {}) {
	        return new Segment(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.text = source["text"];
	        this.item = source["item"];
	    }
	}
	export class Item {
	    value: string;
	    kind: string;
	    placeholder: string;
	    field: string;
	    rule: string;
	    detector: string;
	    confidence: string;
	    selected: boolean;
	    new: boolean;
	    count: number;
	    hint: string;
	
	    static createFrom(source: any = {}) {
	        return new Item(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.value = source["value"];
	        this.kind = source["kind"];
	        this.placeholder = source["placeholder"];
	        this.field = source["field"];
	        this.rule = source["rule"];
	        this.detector = source["detector"];
	        this.confidence = source["confidence"];
	        this.selected = source["selected"];
	        this.new = source["new"];
	        this.count = source["count"];
	        this.hint = source["hint"];
	    }
	}
	export class Analysis {
	    output: string;
	    items: Item[];
	    input: Segment[];
	    masked: Segment[];
	    existing: string[];
	    warnings: string[];
	
	    static createFrom(source: any = {}) {
	        return new Analysis(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.output = source["output"];
	        this.items = this.convertValues(source["items"], Item);
	        this.input = this.convertValues(source["input"], Segment);
	        this.masked = this.convertValues(source["masked"], Segment);
	        this.existing = source["existing"];
	        this.warnings = source["warnings"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class Problem {
	    text: string;
	    reason: string;
	    count: number;
	
	    static createFrom(source: any = {}) {
	        return new Problem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.text = source["text"];
	        this.reason = source["reason"];
	        this.count = source["count"];
	    }
	}
	export class RestoreSegment {
	    text: string;
	    kind: string;
	    ref: number;
	    source?: string;
	
	    static createFrom(source: any = {}) {
	        return new RestoreSegment(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.text = source["text"];
	        this.kind = source["kind"];
	        this.ref = source["ref"];
	        this.source = source["source"];
	    }
	}

}

export namespace main {
	
	export class CopyMaskedResult {
	    analysis?: engine.Analysis;
	    masked: number;
	    added: number;
	    reused: number;
	    evicted: vault.Summary[];
	    count: number;
	
	    static createFrom(source: any = {}) {
	        return new CopyMaskedResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.analysis = this.convertValues(source["analysis"], engine.Analysis);
	        this.masked = source["masked"];
	        this.added = source["added"];
	        this.reused = source["reused"];
	        this.evicted = this.convertValues(source["evicted"], vault.Summary);
	        this.count = source["count"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class CopyRestoredResult {
	    restored: number;
	    clearSeconds: number;
	
	    static createFrom(source: any = {}) {
	        return new CopyRestoredResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.restored = source["restored"];
	        this.clearSeconds = source["clearSeconds"];
	    }
	}
	export class ProxyStats {
	    requests: number;
	    forwarded: number;
	    rejected: Record<string, number>;
	    masked: Record<string, number>;
	    restored: number;
	    notFound: number;
	
	    static createFrom(source: any = {}) {
	        return new ProxyStats(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.requests = source["requests"];
	        this.forwarded = source["forwarded"];
	        this.rejected = source["rejected"];
	        this.masked = source["masked"];
	        this.restored = source["restored"];
	        this.notFound = source["notFound"];
	    }
	}
	export class ProxyStatsHistory {
	    window: string;
	    available: boolean;
	    totals: statsdb.Totals;
	    daily: statsdb.DailyPoint[];
	
	    static createFrom(source: any = {}) {
	        return new ProxyStatsHistory(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.window = source["window"];
	        this.available = source["available"];
	        this.totals = this.convertValues(source["totals"], statsdb.Totals);
	        this.daily = this.convertValues(source["daily"], statsdb.DailyPoint);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ProxyStatus {
	    enabled: boolean;
	    running: boolean;
	    busy: boolean;
	    address: string;
	    port: number;
	    error: string;
	    stats: ProxyStats;
	
	    static createFrom(source: any = {}) {
	        return new ProxyStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabled = source["enabled"];
	        this.running = source["running"];
	        this.busy = source["busy"];
	        this.address = source["address"];
	        this.port = source["port"];
	        this.error = source["error"];
	        this.stats = this.convertValues(source["stats"], ProxyStats);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RestoredInfo {
	    placeholder: string;
	    kind: string;
	    count: number;
	    review: boolean;
	    field: string;
	    hint: string;
	
	    static createFrom(source: any = {}) {
	        return new RestoredInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.placeholder = source["placeholder"];
	        this.kind = source["kind"];
	        this.count = source["count"];
	        this.review = source["review"];
	        this.field = source["field"];
	        this.hint = source["hint"];
	    }
	}
	export class RestoreView {
	    segments: engine.RestoreSegment[];
	    restored: RestoredInfo[];
	    problems: engine.Problem[];
	    length: number;
	
	    static createFrom(source: any = {}) {
	        return new RestoreView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.segments = this.convertValues(source["segments"], engine.RestoreSegment);
	        this.restored = this.convertValues(source["restored"], RestoredInfo);
	        this.problems = this.convertValues(source["problems"], engine.Problem);
	        this.length = source["length"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class Settings {
	    clipboardClearSeconds: number;
	    language: string;
	    proxyEnabled: boolean;
	    proxyPort: number;
	
	    static createFrom(source: any = {}) {
	        return new Settings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.clipboardClearSeconds = source["clipboardClearSeconds"];
	        this.language = source["language"];
	        this.proxyEnabled = source["proxyEnabled"];
	        this.proxyPort = source["proxyPort"];
	    }
	}
	export class Status {
	    ready: boolean;
	    error: string;
	    errorKind: string;
	    count: number;
	    limit: number;
	    dataDir: string;
	    keyStorage: string;
	    version: string;
	    devMode: boolean;
	    language: string;
	    policyError: string;
	
	    static createFrom(source: any = {}) {
	        return new Status(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ready = source["ready"];
	        this.error = source["error"];
	        this.errorKind = source["errorKind"];
	        this.count = source["count"];
	        this.limit = source["limit"];
	        this.dataDir = source["dataDir"];
	        this.keyStorage = source["keyStorage"];
	        this.version = source["version"];
	        this.devMode = source["devMode"];
	        this.language = source["language"];
	        this.policyError = source["policyError"];
	    }
	}
	export class UnreadableFile {
	    name: string;
	    size: number;
	    // Go type: time
	    modTime: any;
	
	    static createFrom(source: any = {}) {
	        return new UnreadableFile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.size = source["size"];
	        this.modTime = this.convertValues(source["modTime"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace policy {
	
	export class Rule {
	    name: string;
	    kind: string;
	    match: string;
	    pattern: string;
	
	    static createFrom(source: any = {}) {
	        return new Rule(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.kind = source["kind"];
	        this.match = source["match"];
	        this.pattern = source["pattern"];
	    }
	}
	export class Config {
	    kinds: Record<string, string>;
	    heuristic: boolean;
	    terms: string[];
	    termsIgnoreCase: boolean;
	    termsWholeWord: boolean;
	    allow: string[];
	    rules: Rule[];
	
	    static createFrom(source: any = {}) {
	        return new Config(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.kinds = source["kinds"];
	        this.heuristic = source["heuristic"];
	        this.terms = source["terms"];
	        this.termsIgnoreCase = source["termsIgnoreCase"];
	        this.termsWholeWord = source["termsWholeWord"];
	        this.allow = source["allow"];
	        this.rules = this.convertValues(source["rules"], Rule);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace statsdb {
	
	export class DailyPoint {
	    day: string;
	    requests: number;
	    forwarded: number;
	    rejected: number;
	    masked: number;
	    restored: number;
	    notFound: number;
	
	    static createFrom(source: any = {}) {
	        return new DailyPoint(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.day = source["day"];
	        this.requests = source["requests"];
	        this.forwarded = source["forwarded"];
	        this.rejected = source["rejected"];
	        this.masked = source["masked"];
	        this.restored = source["restored"];
	        this.notFound = source["notFound"];
	    }
	}
	export class Totals {
	    requests: number;
	    forwarded: number;
	    rejected: Record<string, number>;
	    masked: Record<string, number>;
	    restored: number;
	    notFound: number;
	
	    static createFrom(source: any = {}) {
	        return new Totals(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.requests = source["requests"];
	        this.forwarded = source["forwarded"];
	        this.rejected = source["rejected"];
	        this.masked = source["masked"];
	        this.restored = source["restored"];
	        this.notFound = source["notFound"];
	    }
	}

}

export namespace vault {
	
	export class Summary {
	    placeholder: string;
	    kind: string;
	    field: string;
	    hint: string;
	    batch: string;
	    // Go type: time
	    created: any;
	    // Go type: time
	    used: any;
	    latest: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Summary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.placeholder = source["placeholder"];
	        this.kind = source["kind"];
	        this.field = source["field"];
	        this.hint = source["hint"];
	        this.batch = source["batch"];
	        this.created = this.convertValues(source["created"], null);
	        this.used = this.convertValues(source["used"], null);
	        this.latest = source["latest"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

