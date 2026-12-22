export const FLASH_ORIGIN = "https://hros.flashapp.com.br";
export const FLASH_READY = "julius-flash-ready";
export const FLASH_SESSION = "julius-flash-session";

// Cognito keeps one set of keys per person who signed in on this browser, all
// under "CognitoIdentityServiceProvider.<client>.<user>.". The token and the
// device key must come from the same one: the last to sign in.
const READ_SESSION =
  "const g=k=>localStorage.getItem(k)??undefined;" +
  "const k=Object.keys(localStorage).filter(x=>x.startsWith('CognitoIdentityServiceProvider.'));" +
  "const u=k.filter(x=>x.endsWith('.refreshToken')).map(x=>x.slice(0,-13));" +
  "const l=k.filter(x=>x.endsWith('.LastAuthUser')).map(x=>x.slice(0,-12)+g(x));" +
  "const p=u.find(x=>l.includes(x))??(u.length===1?u[0]:undefined);" +
  "const r=p&&g(p+'.refreshToken');" +
  "const s=JSON.stringify({refresh_token:r,device_key:p&&g(p+'.deviceKey')});";

/** Manual fallback, run in the Flash site's console. */
export const FLASH_SNIPPET = `(()=>{${READ_SESSION}copy(s);return 'OK'})()`;

/**
 * Bookmark run on the Flash site: opens Julius and hands it the session with
 * postMessage, only to this Julius's origin and only once its page asks. The
 * session never goes in a URL, which browsers keep in history.
 */
export function flashBookmarklet(juliusOrigin: string, messages: { wrongSite: string; signedOut: string; popupBlocked: string }): string {
  const origin = JSON.stringify(juliusOrigin);
  const code =
    `(()=>{if(location.origin!==${JSON.stringify(FLASH_ORIGIN)}){alert(${JSON.stringify(messages.wrongSite)});return}` +
    READ_SESSION +
    `if(!r){alert(${JSON.stringify(messages.signedOut)});return}` +
    `const w=window.open(${origin}+'/configuracoes/conexoes#flash');` +
    `if(!w){alert(${JSON.stringify(messages.popupBlocked)});return}` +
    `addEventListener('message',function h(e){if(e.source!==w||e.origin!==${origin}||e.data!=='${FLASH_READY}')return;` +
    `removeEventListener('message',h);w.postMessage({type:'${FLASH_SESSION}',session:s},${origin})})})()`;
  return `javascript:${encodeURIComponent(code)}`;
}
