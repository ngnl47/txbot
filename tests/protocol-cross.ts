import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
import { encodeCommand, decodeCommand } from "../../txclient/src/protocol/codec.ts";
import { Schemas } from "../../txclient/src/gen/schema.ts";
import { CommandSchemas, CommandNamesByHash, ResponseNamesByRoute, NotificationNamesByRoute, resolveCommandRoute, type CommandName } from "../../txclient/src/gen/cmd.ts";

// 使用现有 TS 产物，独立声明期望值；不将 Go 解码结果反灌为期望值。
const item = { itemId: 1001, quantity: Number.MAX_SAFE_INTEGER };
const member = { roleId: 100000000001, rank: 1, score: 12.5, serverId: 1, name: "重复中文", headImg: "", level: 2, legionId: 0, legionName: "", lordLvl: 3, achievedAt: 1700000000000 };
const samples: Record<string, unknown> = {
 Bag_Claim: {},
 Bag_ClaimResp: { reward: item, items: new Map([[1001,item],[1002,null]]) },
 Rank_GetServerRankResp: { list: [member,null], myRank: member },
 PVP_Act: { roomId: 470001 },
 FightRoom_State: { roomId: 470001, frame: 0, actions: 2, ended: false },
};
const dir=mkdtempSync(join(tmpdir(),"txbot-protocol-")), path=join(dir,"exchange.json");
function go(mode:string){
 const result=spawnSync("go",["test","./tests","-run","^TestProtocolExchange$","-count=1"],{cwd:fileURLToPath(new URL("../",import.meta.url)),env:{...process.env,TXBOT_EXCHANGE_FILE:path,TXBOT_EXCHANGE_MODE:mode},encoding:"utf8",timeout:120000});
 assert.equal(result.status,0,`${result.error??""}\n${result.stdout}\n${result.stderr}`);
}
try {
 go("encode");
 const fromGo=JSON.parse(readFileSync(path,"utf8"));
 assert.deepEqual(Object.keys(fromGo.commands).sort(),Object.keys(CommandSchemas).sort());
 assert.deepEqual(fromGo.responses,ResponseNamesByRoute);
 assert.deepEqual(fromGo.notifications,NotificationNamesByRoute);
 for(const [name,d] of Object.entries(fromGo.commands) as [CommandName,any][]){
  const descriptor=CommandSchemas[name];
  assert.equal(d.CommandHash,descriptor.commandHash);assert.equal(d.RouteID,descriptor.routeID);
  assert.equal(d.Kind,descriptor.kind);
  assert.equal(d.LinkedResponse,"response" in descriptor ? descriptor.response : "");
  assert.equal(CommandNamesByHash[d.CommandHash],name);
  if(descriptor.kind === "request"){const route=resolveCommandRoute(name);assert.equal(d.Route.ToService,route.toService);assert.equal(d.Route.Stateful,route.stateful);}
 }
 assert.deepEqual(Object.keys(fromGo.bodies).sort(),Object.keys(samples).sort());
 const toGo:Record<string,string>={};
 for(const [name,value] of Object.entries(samples)){
  assert.deepEqual(decodeCommand(name,new Uint8Array(Buffer.from(fromGo.bodies[name],"hex")),Schemas),value,name);
  toGo[name]=Buffer.from(encodeCommand(name,value,Schemas)).toString("hex");
 }
 writeFileSync(path,JSON.stringify(toGo));go("decode");
 console.log("T0：Bag/Rank/PVP Go↔TS BON 互通及全部命令映射通过");
}finally{rmSync(dir,{recursive:true,force:true});}
