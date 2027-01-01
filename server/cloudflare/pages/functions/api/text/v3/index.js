import {gateway} from "../../../../../gateway.mjs";
export function onRequest(context) { return gateway(context.request,context.env); }
