export type Run = {
 id?:string; mode?:string; state:string; phase:string; version?:string; started?:string; end?:string; clean?:boolean
 errors?:string[]; warnings?:string[]; previous?:{id:string;state:string;mode:string}
 rows?:{os:number;model:string;scenario?:string;diagnostics?:{file:string;events:{kind:string;process?:string;reason?:string;main?:string[]}[];samples:number;missing?:string[]}[];boots:{seconds:number}[];checks:[string,unknown,unknown,boolean][];errors:string[];warnings:string[];newErrors?:string[];resolved?:string[]}[]
}
