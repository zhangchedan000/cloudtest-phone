type Install = {
 state: string
 file: string
 seconds: number
 error?: string
 attempts: {number: number; sessionId?: string; outcome?: string; packageState?: string}[]
 snapshots: {at: string; session: string; focus: string; verification: string[]}[]
}

type Pixels = {
 pixels?:number; different?:number; errors?:number; changed?:number; control?:number; maxTexture?:number
}
type ContextResult = {
 readState:string; pngState:string; readback:Pixels; png:{frames?:number;mismatches?:number}
}
type NativeGraphics = Pixels & {
 state:string; renderer?:string; version?:string; systemRenderer?:string; systemGLES?:string
 reason?:string; elapsedMs?:number; declared?:string; declaredMaxTexture?:number
}

export type Run = {
 id?:string; mode?:string; state:string; phase:string; version?:string; started?:string; end?:string; clean?:boolean
 errors?:string[]; warnings?:string[]; previous?:{id:string;state:string;mode:string}
 rows?:{standaloneGraphics?:NativeGraphics;nativeGraphics?:NativeGraphics;browser?:{state:string;reason?:string;readySeconds?:number;webGL?:Pixels;contexts?:Record<string,ContextResult>;screenshot?:string};crossVersion?:boolean;profileSource?:string;os:number;model:string;scenario?:string;installation?:Install;diagnostics?:{file:string;events:{kind:string;process?:string;reason?:string;main?:string[]}[];samples:number;missing?:string[]}[];boots:{seconds:number}[];checks:[string,unknown,unknown,boolean][];errors:string[];warnings:string[];newErrors?:string[];resolved?:string[]}[]
}
