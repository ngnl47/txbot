import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
import { encodeCommand, decodeCommand } from "../../txclient/src/protocol/codec.ts";
import { Schemas } from "../../txclient/src/gen/schema.ts";
import { CommandSchemas, CommandNamesByHash, ResponseNamesByRoute, NotificationNamesByRoute, resolveRequest, type CommandName } from "../../txclient/src/gen/cmd.ts";

// 使用现有 TS 产物，独立声明期望值；不将 Go 解码结果反灌为期望值。
const item = { itemId: 1001, quantity: Number.MAX_SAFE_INTEGER };
const member = { roleId: 100000000001, rank: 1, score: 12.5, serverId: 1, name: "重复中文", headImg: "", level: 2, legionId: 0, legionName: "", lordLvl: 3, achievedAt: 1700000000000 };
const emptyState = {map:{mapID:0,name:"",playerCount:0,prepareSeconds:0,battleSeconds:0,clientMapResource:"",allowUnderfilledStart:false,allowOwnerStart:false},ownerRoleID:0,members:null,stage:"",createdAt:0,prepareEndsAt:0,battleStartsAt:0,battleEndsAt:0};
const samples: Record<string, unknown> = {
 FightRoom_List:{mapID:1001,afterRoomID:470000,limit:10},
 FightRoom_ListResp:{rooms:[{...emptyState,roomId:470001,stage:"preparing",frame:0,actions:0,ended:false}],nextRoomID:470001},
 FightRoom_Join:{roomId:470001,team:2},
 FightRoom_Current:{},
 FightRoom_CurrentResp:{status:"pending",roomId:470001,state:null},
 FightRoom_Create: {mapID:1001,options:{prepareSeconds:0,battleSeconds:null,allowUnderfilledStart:null,allowOwnerStart:false}},
 FightRoom_StartFight: {roomId:470001},
 Bag_Claim: {},
 Bag_ClaimResp: { reward: item, items: new Map([[1001,item],[1002,null]]) },
 Rank_GetServerRankResp: { list: [member,null], myRank: member },
 PVP_Probe: {roomId:470001},
 PVP_ProbeResp: {timelineID:"epoch-a",receivedMicros:5010000,sentMicros:5040000,frameMicros:50000,sealedFrame:100,futureFrames:8,endFrame:1200},
 PVP_Input: { roomId:470001,targetFrame:8,inputSeq:2,moveX:-3,moveY:4,commands:[{commandID:1,code:9}] },
 PVP_Frames: {roomId:470001,timelineID:"epoch-a",frames:[{number:8,inputs:[{roleID:1001,inputSeq:2,moveX:-3,moveY:4,commands:[{commandID:1,code:9}]}]}]},
 PVP_ConnectResp: {state:{...emptyState,roomId:470001,frame:8,actions:2,ended:false},timelineID:"epoch-a",recoveryFrame:8,commandID:99},
 PVP_Resume: {roomId:470001,ticket:"ticket",timelineID:"epoch-a",executedFrame:3},
 PVP_ResumeResp: {state:{...emptyState,roomId:470001,frame:8,actions:0,ended:false},timelineID:"epoch-a",recoveryFrame:8,commandID:99},
 PVP_Catchup: {roomId:470001,timelineID:"epoch-a",afterFrame:3},
 PVP_CatchupResp: {roomId:470001,timelineID:"epoch-a",throughFrame:8,frames:[{number:4,inputs:null}]},
 PVP_Progress: {roomId:470001,timelineID:"epoch-a",receivedFrame:8,executedFrame:7},
 PVP_ProgressResp: {roomId:470001,timelineID:"epoch-a",receivedFrame:8,executedFrame:7,ready:false},
 PVP_Act: { roomId: 470001 },
 FightRoom_State: {...emptyState, roomId:470001,stage:"preparing",ownerRoleID:1001,members:[{roleID:1001,team:1,left:false},{roleID:1002,team:2,left:false}],frame:0,actions:2,ended:false},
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
  assert.equal("Route" in d, false);
  assert.equal("route" in descriptor, false);
  if(descriptor.kind === "request"){assert.deepEqual(resolveRequest(name),{commandHash:d.CommandHash,routeID:d.RouteID});}
 }
 assert.deepEqual(Object.keys(fromGo.bodies).sort(),Object.keys(samples).sort());
 const toGo:Record<string,string>={};
 for(const [name,value] of Object.entries(samples)){
  assert.deepEqual(decodeCommand(name,new Uint8Array(Buffer.from(fromGo.bodies[name],"hex")),Schemas),value,name);
  toGo[name]=Buffer.from(encodeCommand(name,value,Schemas)).toString("hex");
 }
 writeFileSync(path,JSON.stringify(toGo));go("decode");
 console.log("Bag/Rank/PVP 及嵌套确认帧 Go↔TS BON 互通及全部命令映射通过");
}finally{rmSync(dir,{recursive:true,force:true});}
